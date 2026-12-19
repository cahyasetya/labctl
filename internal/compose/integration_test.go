//go:build integration

package compose

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/cahyasetya/labctl/internal/catalog"
)

// Shell commands that store 42 in a service and read it back. $C is the
// container and $P the compose project.
var probes = map[string]struct{ write, read string }{
	"postgres": {
		`docker exec $C psql -h 127.0.0.1 -U dev -d dev -c "create table kept (v int)" -c "insert into kept values (42)"`,
		`docker exec $C psql -h 127.0.0.1 -U dev -d dev -tAc "select v from kept"`,
	},
	// Written to the primary and read from a replica, both through HAProxy.
	"postgres-ha": {
		`docker exec $C psql postgres://dev:dev@haproxy:5432/dev -c "create table kept (v int)" -c "insert into kept values (42)"`,
		`docker exec $C psql postgres://dev:dev@haproxy:5433/dev -tAc "select v from kept where pg_is_in_recovery()"`,
	},
	"grafana": {
		`docker exec $C curl -fsS -H 'Content-Type: application/json' -d '{"uid":"kept","title":"42"}' localhost:3000/api/folders`,
		`docker exec $C curl -fsS localhost:3000/api/folders/kept | grep -o '"title":"42"' | grep -o 42`,
	},
	"redis": {
		`docker exec $C redis-cli set kept 42`,
		`docker exec $C redis-cli get kept`,
	},
	// Written through the primary and read from a replica.
	"redis-sentinel": {
		`docker exec $C sh -c '` + viaSentinel + ` set kept 42'`,
		`docker exec $P-node3-1 sh -c 'redis-cli -p $PORT get kept'`,
	},
	// Read through a node that sends the client on.
	"redis-cluster": {
		`docker exec $C sh -c '` + viaCluster + ` set kept 42'`,
		`docker exec $P-node6-1 sh -c '` + viaCluster + ` get kept'`,
	},
	"scylla": {
		`docker exec $C cqlsh 127.0.0.1 -e "create keyspace k with replication = {'class': 'NetworkTopologyStrategy', 'replication_factor': 1}; create table k.kept (v int primary key); insert into k.kept (v) values (42)"`,
		`docker exec $C cqlsh 127.0.0.1 -e "select v from k.kept" | grep -o 42`,
	},
	// A copy on every node, read through another node with all of them answering.
	"scylla-cluster": {
		`docker exec $C cqlsh 127.0.0.1 -e "create keyspace k with replication = {'class': 'NetworkTopologyStrategy', 'replication_factor': 3}; create table k.kept (v int primary key); insert into k.kept (v) values (42)"`,
		`docker exec $P-node3-1 cqlsh 127.0.0.1 -e "consistency all; select v from k.kept" | grep -ow 42`,
	},
	// A copy on every broker, written through one and read through another.
	"redpanda": {
		`docker exec $C rpk -X brokers=node1:29092 topic create kept -r 3 && echo 42 | docker exec -i $C rpk -X brokers=node1:29092 topic produce kept`,
		`docker exec $P-node3-1 rpk -X brokers=node3:29092 topic consume kept -n 1 -f '%v'`,
	},
}

// Runs the real catalog under throwaway project names, so it never touches the
// data of the real services.
func TestServiceKeepsDataAcrossRestart(t *testing.T) {
	for _, s := range catalog.All() {
		t.Run(s.Name, func(t *testing.T) {
			t.Parallel()
			probe, ok := probes[s.Name]
			if !ok {
				t.Fatal("no probe for this service")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
			defer cancel()
			if s.ShellService == "" {
				s.ShellService = s.Name
			}
			s.Name = "itest-" + s.Name
			s.Port += 10000 // the usual ports may be in use
			container := s.Container()
			c := New()
			t.Cleanup(func() {
				if t.Failed() {
					out, _ := exec.Command("docker", "logs", "--tail", "40", container).CombinedOutput()
					t.Logf("container logs:\n%s", out)
				}
				if _, err := c.compose(context.Background(), s, "down", "--volumes"); err != nil {
					t.Error("cleanup:", err)
				}
			})

			inPlace := false
			start := func() {
				t.Helper()
				begin := time.Now()
				if err := c.Up(ctx, s); err != nil {
					t.Fatal(err)
				}
				for {
					got, err := c.Status(ctx, s)
					if err != nil {
						t.Fatal(err)
					}
					if got == Ready {
						t.Logf("ready after %s", time.Since(begin).Round(100*time.Millisecond))
						return
					}
					// Nodes that are replaced one by one miss each other for a moment.
					if got != Starting && !(inPlace && got == Unhealthy) {
						t.Fatalf("got %q while starting", got)
					}
					time.Sleep(200 * time.Millisecond)
				}
			}
			sh := func(script string) string {
				t.Helper()
				cmd := exec.CommandContext(ctx, "sh", "-c", script)
				cmd.Env = append(os.Environ(), "C="+container, "P="+s.Project())
				var stderr strings.Builder
				cmd.Stderr = &stderr
				out, err := cmd.Output()
				if err != nil {
					t.Fatalf("%s: %v\n%s%s", script, err, out, stderr.String())
				}
				return strings.TrimSpace(string(out))
			}

			start()
			sh(probe.write)
			checkTools(t, ctx, c, s)
			if err := c.Down(ctx, s); err != nil {
				t.Fatal(err)
			}
			if got, err := c.Status(ctx, s); err != nil || got != Stopped {
				t.Fatalf("after down: %q, %v", got, err)
			}
			s.Memory, s.CPUs = "800M", 2
			start()
			if got := sh(probe.read); got != "42" {
				t.Fatalf("got %q, want 42", got)
			}
			if got := sh(`docker inspect $C --format '{{.HostConfig.Memory}} {{.HostConfig.NanoCpus}} {{.Config.Cmd}}'`); !strings.HasPrefix(got, "838860800 2000000000 ") &&
				!(strings.Contains(got, "--memory=800M") && strings.Contains(got, "--smp=2")) {
				t.Errorf("limits not used: %s", got)
			}
			// Back to the defaults while it runs, as after editing the config.
			inPlace = true
			s.Memory = ""
			if !s.KeepsCores {
				s.CPUs = 0
			}
			start()
			if got := sh(probe.read); got != "42" {
				t.Fatalf("after removing the limits: got %q, want 42", got)
			}
		})
	}
}

// Runs the example commands on every node.
func checkTools(t *testing.T, ctx context.Context, c *Client, s catalog.Service) {
	t.Helper()
	nodes, helpers, err := c.Members(ctx, s)
	if err != nil || len(nodes) < max(s.Nodes, 1) {
		t.Fatalf("got nodes %+v, %v", nodes, err)
	}
	t.Logf("nodes %+v, helpers %+v", nodes, helpers)
	primaries := 0
	for _, n := range nodes {
		if n.Role == "primary" {
			primaries++
		}
		if s.Role != "" && n.Role == "" {
			t.Errorf("%s has no role", n.Name)
		}
		tools := s.ToolsOn(n.Name)
		if len(tools) == 0 {
			t.Errorf("%s has no tools", n.Name)
		}
		for _, tool := range tools {
			out, err := exec.CommandContext(ctx, "docker", inContainer(s, "-i", n.Container, "sh", "-c", tool)...).CombinedOutput()
			var exit *exec.ExitError
			// Right after the start, brokers may not have noticed each other yet.
			if tool == "rpk cluster health" && errors.As(err, &exit) && exit.ExitCode() == 10 {
				continue
			}
			if err != nil {
				t.Errorf("%s on %s: %v\n%s", tool, n.Name, err, out)
			}
		}
	}
	if s.Role != "" && primaries == 0 {
		t.Error("no primary")
	}
}

// Resizes a real cluster. It comes after the test above, because both use the
// cluster's network addresses.
func TestResizeScyllaCluster(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	var s catalog.Service
	for _, c := range catalog.All() {
		if c.Name == "scylla-cluster" {
			s = c
		}
	}
	s.Name = "itest-resize"
	c := New()
	t.Cleanup(func() {
		if err := c.Reset(context.Background(), s); err != nil {
			t.Error("cleanup:", err)
		}
	})
	node := func(i int) string { return fmt.Sprintf("%s-node%d-1", s.Project(), i) }
	cql := func(i int, q string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, "docker", "exec", node(i), "cqlsh", "127.0.0.1", "-e", q).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", q, err, out)
		}
		return string(out)
	}
	// settled waits until the cluster is ready and checks its size and data.
	settled := func(nodes int, data bool) {
		t.Helper()
		begin := time.Now()
		for {
			got, err := c.Status(ctx, s)
			if err != nil {
				t.Fatal(err)
			}
			if got == Ready {
				break
			}
			if got != Starting {
				t.Fatalf("got %q", got)
			}
			time.Sleep(300 * time.Millisecond)
		}
		if got, err := c.Nodes(ctx, s); err != nil || got != nodes {
			t.Fatalf("got %d nodes, %v; want %d", got, err, nodes)
		}
		out, err := exec.CommandContext(ctx, "docker", "exec", node(1), "nodetool", "status").Output()
		if err != nil || strings.Count(string(out), "\nUN ") != nodes {
			t.Fatalf("want %d nodes up, %v:\n%s", nodes, err, out)
		}
		if data {
			if got := cql(nodes, "consistency all; select count(*) from k.kept"); !strings.Contains(got, " 200\n") {
				t.Fatalf("data is missing with %d nodes:\n%s", nodes, got)
			}
		}
		t.Logf("%d nodes ready after %s", nodes, time.Since(begin).Round(100*time.Millisecond))
	}
	resize := func(nodes int) {
		t.Helper()
		begin := time.Now()
		if err := c.SetNodes(ctx, s, nodes); err != nil {
			t.Fatal(err)
		}
		t.Logf("resize to %d took %s", nodes, time.Since(begin).Round(100*time.Millisecond))
	}

	s.Nodes = 1
	if err := c.Up(ctx, s); err != nil {
		t.Fatal(err)
	}
	settled(1, false)
	resize(3)
	settled(3, false)
	cql(1, "create keyspace k with replication = {'class': 'NetworkTopologyStrategy', 'replication_factor': 3}; create table k.kept (v int primary key)")
	var rows strings.Builder
	for i := range 200 {
		fmt.Fprintf(&rows, "insert into k.kept (v) values (%d);", i)
	}
	cql(1, rows.String())
	settled(3, true)
	resize(5)
	settled(5, true)

	// All five have to come back after a restart, whatever Nodes says.
	if err := c.Down(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err := c.Up(ctx, s); err != nil {
		t.Fatal(err)
	}
	settled(5, true)

	// As if labctl was closed after the node left but before it was removed.
	if out, err := exec.CommandContext(ctx, "docker", "exec", node(5), "nodetool", "decommission").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	resize(3)
	settled(3, true)

	// Three copies do not fit on two nodes.
	err := c.SetNodes(ctx, s, 2)
	t.Log("shrinking too far:", err)
	if err == nil {
		t.Fatal("should refuse")
	}
	settled(3, true)
}

// Resizes a real Redpanda cluster, with a few messages in it.
func TestResizeRedpanda(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	var s catalog.Service
	for _, c := range catalog.All() {
		if c.Redpanda {
			s = c
		}
	}
	s.Name = "itest-resize-redpanda"
	c := New()
	reset := func() {
		if err := c.Reset(context.Background(), s); err != nil {
			t.Error("cleanup:", err)
		}
	}
	t.Cleanup(reset)
	rpk := func(args ...string) string {
		t.Helper()
		out, err := c.rpk(ctx, s, args...)
		if err != nil {
			t.Fatalf("rpk %s: %v", args, err)
		}
		return string(out)
	}
	produce := func(topic string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "docker", "exec", "-i", s.Container(), "rpk", "-X", "brokers=node1:29092", "topic", "produce", topic)
		cmd.Stdin = strings.NewReader("a\nb\nc\n")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	settled := func(nodes int) {
		t.Helper()
		err := poll(ctx, 2*time.Minute, func() (bool, error) {
			state, err := c.Status(ctx, s)
			if err != nil || state != Ready {
				return false, err
			}
			var brokers []struct {
				Alive bool `json:"is_alive"`
			}
			if err := c.admin(ctx, s.Container(), "brokers", &brokers); err != nil {
				return false, nil // still starting
			}
			alive := 0
			for _, b := range brokers {
				if b.Alive {
					alive++
				}
			}
			return alive == nodes && len(brokers) == nodes, nil
		})
		if err != nil {
			t.Fatalf("waiting for %d brokers: %v", nodes, err)
		}
		if got, err := c.Nodes(ctx, s); err != nil || got != nodes {
			t.Fatalf("got %d nodes, %v; want %d", got, err, nodes)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	must(c.Up(ctx, s))
	settled(3)
	rpk("topic", "create", "kept", "-r", "3")
	produce("kept")
	rpk("topic", "consume", "kept", "-g", "readers", "-n", "1") // creates the consumer group data
	must(c.SetNodes(ctx, s, 5))
	settled(5)
	must(c.Down(ctx, s))
	must(c.Up(ctx, s))
	settled(5)
	must(c.SetNodes(ctx, s, 3))
	settled(3)
	err := c.SetNodes(ctx, s, 2)
	t.Log("shrinking too far:", err)
	if err == nil {
		t.Fatal("should refuse")
	}
	settled(3)
	if got := rpk("topic", "consume", "kept", "-n", "3", "-f", "%v"); got != "abc" {
		t.Fatalf("got %q", got)
	}

	// Without data that needs three copies it can go down to one.
	reset()
	s.Nodes = 2
	must(c.Up(ctx, s))
	settled(2)
	rpk("topic", "create", "one", "-p", "4", "-r", "1")
	produce("one")
	must(c.SetNodes(ctx, s, 1))
	settled(1)
	if got := rpk("topic", "consume", "one", "-n", "3", "-f", "%v"); len(got) != 3 {
		t.Fatalf("got %q", got)
	}
}

// Stops the primary of a real cluster. It comes after the first test, because
// both use the same host ports.
func TestPostgresFailover(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var s catalog.Service
	for _, c := range catalog.All() {
		if c.Name == "postgres-ha" {
			s = c
		}
	}
	s.Name = "itest-postgres-ha-failover"
	c := New()
	t.Cleanup(func() {
		if err := c.Reset(context.Background(), s); err != nil {
			t.Error("cleanup:", err)
		}
	})
	docker := func(args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	container := func(node string) string { return s.Project() + "-" + node + "-1" }
	// is asks Patroni on a node whether it has the role.
	is := func(node, role string) bool {
		_, err := docker("exec", container(node), "curl", "-fs", "localhost:8008/"+role)
		return err == nil
	}
	// wait tries until it works and logs how long that took.
	wait := func(what string, works func() bool) {
		t.Helper()
		begin := time.Now()
		for !works() {
			if ctx.Err() != nil {
				t.Fatalf("not %s in time", what)
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Logf("%s after %s", what, time.Since(begin).Round(100*time.Millisecond))
	}
	ready := func() bool {
		got, err := c.Status(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		return got == Ready
	}

	if err := c.Up(ctx, s); err != nil {
		t.Fatal(err)
	}
	wait("ready", ready)
	var old, other string
	for _, node := range []string{"node1", "node2", "node3"} {
		if is(node, "primary") {
			old = node
		} else {
			other = node
		}
	}
	if old == "" || other == "" {
		t.Fatalf("want one primary, got %q and %q", old, other)
	}
	// The same address before and after, from a node that stays up.
	sql := func(q string) (string, error) {
		return docker("exec", container(other), "psql", "postgres://dev:dev@haproxy/dev?connect_timeout=2", "-tAc", q)
	}
	if out, err := sql("create table kept (v int); insert into kept values (1)"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}

	if out, err := docker("stop", container(old)); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	wait("writing to a new primary", func() bool {
		_, err := sql("insert into kept values (2)")
		return err == nil
	})
	if got, err := sql("select string_agg(v::text, ' ' order by v) from kept"); err != nil || got != "1 2" {
		t.Fatalf("got %q, %v; want both rows", got, err)
	}
	wait("no longer ready", func() bool { return !ready() })

	if out, err := docker("start", container(old)); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	wait("ready again", ready)
	if !is(old, "replica") {
		t.Errorf("%s should be a replica now", old)
	}
}

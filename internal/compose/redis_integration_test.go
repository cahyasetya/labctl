//go:build integration

package compose

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/cahyasetya/labctl/internal/catalog"
)

// How a client that knows about failover reaches the key, whichever node has it.
const (
	viaSentinel = `redis-cli -p $(redis-cli -p $PORT sentinel get-master-addr-by-name mymaster | tail -n 1)`
	viaCluster  = `redis-cli -c -p $PORT`
)

func TestRedisSentinelFailover(t *testing.T) {
	testRedisFailover(t, "redis-sentinel", 3, "sentinel2", viaSentinel)
}

func TestRedisClusterFailover(t *testing.T) {
	testRedisFailover(t, "redis-cluster", 6, "node2", viaCluster)
}

// Stops the primary that holds a key, brings it back as a replica, and then
// restarts everything on other ports.
func testRedisFailover(t *testing.T, name string, nodes int, clientIn, client string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	var s catalog.Service
	for _, c := range catalog.All() {
		if c.Name == name {
			s = c
		}
	}
	s.Name = "itest-" + name + "-failover"
	c := New()
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := c.compose(context.Background(), s, "logs", "--tail", "15")
			t.Logf("logs:\n%s", out)
		}
		if err := c.Reset(context.Background(), s); err != nil {
			t.Error("cleanup:", err)
		}
	})
	container := func(service string) string { return s.Project() + "-" + service + "-1" }
	docker := func(args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput(); err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	// in runs a script in a container; it returns "" if that is stopped.
	in := func(service, script string) string {
		out, _ := exec.CommandContext(ctx, "docker", "exec", container(service), "sh", "-c", script).Output()
		return strings.TrimSpace(string(out))
	}
	role := func(service string) string { return in(service, `redis-cli -p $PORT role | head -n 1`) }
	// primary is the node that has the key and accepts writes to it. bar is in
	// the part of the cluster's keys that node1 starts with.
	primary := func() string {
		for i := 1; i <= nodes; i++ {
			node := fmt.Sprintf("node%d", i)
			if role(node) == "master" && in(node, `redis-cli -p $PORT get bar`) == "42" {
				return node
			}
		}
		return ""
	}
	wait := func(what string, done func() bool) {
		t.Helper()
		begin := time.Now()
		for !done() {
			if time.Since(begin) > 90*time.Second || ctx.Err() != nil {
				t.Fatalf("gave up waiting: %s", what)
			}
			time.Sleep(100 * time.Millisecond)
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
	// Copying to replicas happens after the reply, so wait for it.
	if got := in("node1", `printf 'set bar 42\nwait 1 5000\n' | redis-cli -p $PORT`); got != "OK\n1" && got != "OK\n2" {
		t.Fatalf("write: %q", got)
	}

	docker("stop", container("node1"))
	var after string
	wait("a replica took over", func() bool { after = primary(); return after != "" })
	wait("clients find it", func() bool { return in(clientIn, client+" get bar") == "42" })
	if got := in(clientIn, client+" incr bar"); got != "43" {
		t.Fatalf("write after the failover: %q", got)
	}
	if got := in(clientIn, client+" decr bar"); got != "42" {
		t.Fatalf("write after the failover: %q", got)
	}

	docker("start", container("node1"))
	wait("the old primary is a connected replica", func() bool {
		return strings.Contains(in("node1", `redis-cli -p $PORT info replication`), "master_link_status:up")
	})
	wait("ready", ready)
	if got := primary(); got != after {
		t.Fatalf("primary is %q, want %q", got, after)
	}

	// The addresses that the nodes remember have to follow the port.
	if err := c.Down(ctx, s); err != nil {
		t.Fatal(err)
	}
	s.Port += 20
	if err := c.Up(ctx, s); err != nil {
		t.Fatal(err)
	}
	wait("ready on other ports", ready)
	if got := primary(); got != after || role("node1") != "slave" {
		t.Fatalf("primary is %q, want %q", got, after)
	}
	if got := in(clientIn, client+" get bar"); got != "42" {
		t.Fatalf("got %q after the restart", got)
	}
}

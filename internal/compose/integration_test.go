//go:build integration

package compose

import (
	"context"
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
	"redis": {
		`docker exec $C redis-cli set kept 42`,
		`docker exec $C redis-cli get kept`,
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
	// Written through the listener for this machine, read from another
	// container through the internal one.
	"kafka": {
		`echo 42 | docker exec -i $C /opt/kafka/bin/kafka-console-producer.sh --bootstrap-server localhost:9092 --topic kept`,
		`docker run --rm --network ${P}_default $(docker inspect -f '{{.Config.Image}}' $C) /opt/kafka/bin/kafka-console-consumer.sh --bootstrap-server kafka:29092 --topic kept --from-beginning --max-messages 1 --timeout-ms 30000`,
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
					if got != Starting {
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
			if err := c.Down(ctx, s); err != nil {
				t.Fatal(err)
			}
			if got, err := c.Status(ctx, s); err != nil || got != Stopped {
				t.Fatalf("after down: %q, %v", got, err)
			}
			start()
			if got := sh(probe.read); got != "42" {
				t.Fatalf("got %q, want 42", got)
			}
		})
	}
}

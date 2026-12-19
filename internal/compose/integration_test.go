//go:build integration

package compose

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/cahyasetya/labctl/internal/catalog"
)

// Runs the real Postgres entry under a throwaway project name, so it never
// touches the data of the real one. Port 5432 must be free.
func TestPostgresKeepsDataAcrossRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	s := catalog.All()[0]
	s.Name = "itest-postgres"
	c := New()
	t.Cleanup(func() {
		if _, err := c.compose(context.Background(), s, "down", "--volumes"); err != nil {
			t.Error("cleanup:", err)
		}
	})

	start := func() {
		t.Helper()
		if err := c.Up(ctx, s); err != nil {
			t.Fatal(err)
		}
		for {
			got, err := c.Status(ctx, s)
			if err != nil {
				t.Fatal(err)
			}
			if got == Ready {
				return
			}
			if got != Starting {
				t.Fatalf("got %q while starting", got)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	sql := func(q string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, "docker", "exec", s.Project()+"-postgres-1",
			"psql", "-h", "127.0.0.1", "-U", "dev", "-d", "dev", "-tAc", q).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", q, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	start()
	sql("create table kept (v int); insert into kept values (42)")
	if err := c.Down(ctx, s); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Status(ctx, s); err != nil || got != Stopped {
		t.Fatalf("after down: %q, %v", got, err)
	}
	start()
	if got := sql("select v from kept"); got != "42" {
		t.Fatalf("got %q, want 42", got)
	}
}

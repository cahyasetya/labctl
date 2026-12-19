//go:build integration

package backend

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/cahyasetya/labctl/internal/catalog"
	"github.com/cahyasetya/labctl/internal/compose"
)

// Runs Redis under a throwaway project and on another host port, so it can run
// next to the catalog tests.
func TestLiveDataFromRedis(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	var s catalog.Service
	for _, c := range catalog.All() {
		if c.Name == "redis" {
			s = c
		}
	}
	s.Compose = bytes.Replace(s.Compose, []byte("\n  redis:\n"), []byte("\n  live-redis:\n"), 1)
	s.Name = "live-redis"
	s.Port = 16379
	b := New()
	t.Cleanup(func() {
		if err := b.Reset(context.Background(), s); err != nil {
			t.Error("cleanup:", err)
		}
	})

	changes := b.Changes()
	if _, err := b.Logs(ctx, s, ""); err == nil {
		t.Error("logs without a container should fail")
	}
	if err := b.Up(ctx, s); err != nil {
		t.Fatal(err)
	}
	for { // readiness must arrive through events alone
		select {
		case <-changes:
		case <-ctx.Done():
			t.Fatal("never became ready")
		}
		if got, err := b.Status(ctx, s); err != nil {
			t.Fatal(err)
		} else if got == compose.Ready {
			break
		}
	}

	if err := b.Up(ctx, s); err != nil {
		t.Errorf("the service's own container is not a conflict: %v", err)
	}
	other := s
	other.Name = "other"
	if err := b.Up(ctx, other); err == nil || !strings.Contains(err.Error(), "container "+s.Container()) {
		t.Errorf("should name the container on the port, got %v", err)
	}

	for { // usage arrives within a few seconds
		all, err := b.Details(ctx)
		if err != nil {
			t.Fatal(err)
		}
		d := all[s.Project()]
		if d.Ports[6379] != 16379 || d.Memory > 1<<30 || d.CPU > 1000 {
			t.Fatalf("details: %+v", d)
		}
		if d.Memory > 1<<20 && d.CPU > 0 && d.Network && d.Containers[s.Container()] == d.Usage {
			t.Logf("usage: %+v", d.Usage)
			break
		}
		select {
		case <-time.After(200 * time.Millisecond):
		case <-ctx.Done():
			t.Fatalf("no usage: %+v", d)
		}
	}

	logCtx, closeLogs := context.WithCancel(ctx)
	defer closeLogs()
	if _, err := b.Logs(logCtx, s, "other"); err == nil {
		t.Error("logs of a container that is not there should fail")
	}
	lines, err := b.Logs(logCtx, s, s.Container())
	if err != nil {
		t.Fatal(err)
	}
	waitLine := func(want string) {
		t.Helper()
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					t.Fatalf("logs ended before %q", want)
				}
				if strings.Contains(line, want) {
					return
				}
			case <-ctx.Done():
				t.Fatalf("no line with %q", want)
			}
		}
	}
	waitLine("Ready to accept connections")
	// A line written after the log was opened has to arrive too.
	if out, err := exec.CommandContext(ctx, "docker", "exec", s.Container(), "redis-cli", "bgsave").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	waitLine("Background saving")
	closeLogs()
	for open := true; open; {
		select {
		case _, open = <-lines:
		case <-time.After(10 * time.Second):
			t.Fatal("closing the logs should end the stream")
		}
	}

	volumes := func() string {
		out, err := exec.CommandContext(ctx, "docker", "volume", "ls", "-q", "--filter", "label=com.docker.compose.project="+s.Project()).Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	if volumes() == "" {
		t.Error("should have a volume before the reset")
	}
	if err := b.Reset(ctx, s); err != nil {
		t.Fatal(err)
	}
	if got := volumes(); got != "" {
		t.Errorf("reset left %s", got)
	}
}

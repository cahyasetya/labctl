package compose

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cahyasetya/labctl/internal/catalog"
)

var svc = catalog.Service{Name: "demo", Compose: []byte("the compose file")}

// fakeDocker returns a client whose docker command is the given shell script.
func fakeDocker(t *testing.T, script string) *Client {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "docker")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Client{bin: bin}
}

func TestStatusReadsBothJSONShapes(t *testing.T) {
	for name, tc := range map[string]struct {
		out  string
		want State
	}{
		"lines": {`{"State":"running","Health":"healthy"}` + "\n" + `{"State":"running","Health":"starting"}`, Starting},
		"array": {`[{"State":"running","Health":"healthy"}]`, Ready},
		"none":  {"", Stopped},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := fakeDocker(t, "cat <<'X'\n"+tc.out+"\nX\n").Status(context.Background(), svc)
			if err != nil || got != tc.want {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestStatusRejectsGarbage(t *testing.T) {
	if _, err := fakeDocker(t, "echo nonsense").Status(context.Background(), svc); err == nil {
		t.Fatal("want an error")
	}
}

func TestStateOf(t *testing.T) {
	healthy := container{State: "running", Health: "healthy"}
	for name, tc := range map[string]struct {
		in   []container
		want State
	}{
		"no healthcheck":       {[]container{{State: "running"}}, Running},
		"unhealthy":            {[]container{{State: "running", Health: "unhealthy"}}, Unhealthy},
		"created, not started": {[]container{{State: "created"}}, Stopped},
		"clean exit":           {[]container{{State: "exited"}}, Stopped},
		"terminated":           {[]container{{State: "exited", ExitCode: 143}}, Stopped},
		"crashed":              {[]container{{State: "exited", ExitCode: 1}}, Failed},
		"crash loop":           {[]container{{State: "restarting"}}, Failed},
		"one of two crashed":   {[]container{healthy, {State: "exited", ExitCode: 1}}, Failed},
		"setup job finished":   {[]container{healthy, {State: "exited"}}, Ready},
	} {
		t.Run(name, func(t *testing.T) {
			if got := stateOf(tc.in); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCommandsTargetTheServiceProject(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	c := fakeDocker(t, `echo "$*" >> `+log+`; cat >> `+log)
	if err := c.Up(context.Background(), svc); err != nil {
		t.Fatal(err)
	}
	if err := c.Down(context.Background(), svc); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, want := range []string{"--project-name labctl-demo", "up --detach", "the compose file", " down\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "volumes") {
		t.Error("down must keep volumes")
	}
}

func TestOwnFilesRunFromTheirFolder(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	own := catalog.Service{Name: "mine", File: filepath.Join(dir, "app.yml"), ShellService: "web", Shell: []string{"bash"}}
	log := filepath.Join(t.TempDir(), "log")
	c := fakeDocker(t, `pwd > `+log+`; echo "$*" >> `+log)
	if err := c.Up(context.Background(), own); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	want := dir + "\ncompose --progress quiet --project-name labctl-mine --project-directory " + dir + " --file " + own.File + " up --detach\n"
	if string(b) != want {
		t.Errorf("got  %s\nwant %s", b, want)
	}
	if got := strings.Join(c.Shell(own).Args, " "); !strings.HasSuffix(got, "--file "+own.File+" exec web bash") {
		t.Errorf("shell: %s", got)
	}
}

func TestPorts(t *testing.T) {
	got, err := fakeDocker(t, `echo '{"services":{"a":{"ports":[{"published":"9200","protocol":"tcp"},{"published":"53","protocol":"udp"}]},"b":{"ports":[{"published":"81"},{"target":5}]},"c":{}}}'`).
		Ports(context.Background(), svc)
	if err != nil || len(got) != 2 || got[0] != 81 || got[1] != 9200 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestErrorsIncludeStderr(t *testing.T) {
	err := fakeDocker(t, "echo 'port is already allocated' >&2; exit 1").Up(context.Background(), svc)
	if err == nil || !strings.Contains(err.Error(), "port is already allocated") {
		t.Fatalf("got %v", err)
	}
}

func TestErrorsLeaveOutWarnings(t *testing.T) {
	err := fakeDocker(t, `echo 'time="2026" level=warning msg="version is obsolete"' >&2; echo 'real problem' >&2; exit 1`).Up(context.Background(), svc)
	if err == nil || err.Error() != "real problem" {
		t.Fatalf("got %v", err)
	}
}

func TestStatusWhileContainersAreRemoved(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	c := fakeDocker(t, `echo x >> `+log+`
[ $(grep -c . `+log+`) -le 2 ] && { echo 'Error response from daemon: No such container: abc' >&2; exit 1; }
exit 0`)
	if got, err := c.Status(context.Background(), svc); err != nil || got != Stopped {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := fakeDocker(t, "echo 'No such container: abc' >&2; exit 1").Status(context.Background(), svc); err == nil {
		t.Fatal("a lasting failure should be reported")
	}
}

func TestHungCommandEndsAtItsDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	begin := time.Now()
	// sleep runs as a child that keeps the output open, as compose does.
	err := fakeDocker(t, "sleep 20\necho done").Ping(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	if took := time.Since(begin); took > 5*time.Second {
		t.Fatalf("took %s", took)
	}
}

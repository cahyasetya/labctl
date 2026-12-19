package compose

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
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

func TestClusterStartsTheNodesItHas(t *testing.T) {
	cluster := catalog.Service{Name: "c", Nodes: 2, MaxNodes: 5}
	for volumes, want := range map[string]string{
		"": "up --detach node1 node2\n",
		"labctl-c_data1 labctl-c_data2 labctl-c_data3": "up --detach node1 node2 node3\n",
	} {
		log := filepath.Join(t.TempDir(), "log")
		c := fakeDocker(t, `case "$1" in volume) echo "`+volumes+`";; *) echo "$*" >> `+log+`;; esac`)
		if err := c.Up(context.Background(), cluster); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(log)
		if err != nil || !strings.HasSuffix(string(b), want) {
			t.Errorf("volumes %q: got %q, %v", volumes, b, err)
		}
	}
}

func TestNodeStaysIfItCannotHandOverItsData(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	c := fakeDocker(t, `echo "$*" >> `+log+`
case "$*" in
*decommission) echo "not enough racks" >&2; exit 1;;
volume\ ls*) echo labctl-c_data1 labctl-c_data2;;
inspect*) echo 10.0.0.2;;
*status) echo "UN 10.0.0.1"; echo "UN 10.0.0.2";;
esac`)
	err := c.SetNodes(context.Background(), catalog.Service{Name: "c", MaxNodes: 5, ShellService: "node1"}, 1)
	if err == nil || !strings.Contains(err.Error(), "cannot take over its data: not enough racks") {
		t.Fatalf("got %v", err)
	}
	if b, _ := os.ReadFile(log); strings.Contains(string(b), " rm ") {
		t.Fatalf("nothing should be removed:\n%s", b)
	}
}

func TestRedpandaRefusesTooFewBrokers(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	c := fakeDocker(t, `echo "$*" >> `+log+`
case "$*" in
volume\ ls*) echo labctl-c_data1 labctl-c_data2 labctl-c_data3 labctl-c_data4;;
*topic\ list*) echo "NAME PARTITIONS REPLICAS"; echo "__consumer_offsets 3 3"; echo "mine 1 1";;
esac`)
	err := c.SetNodes(context.Background(), catalog.Service{Name: "c", MaxNodes: 5, ShellService: "node1", Redpanda: true}, 2)
	if err == nil || !strings.Contains(err.Error(), "at least 3 brokers") {
		t.Fatalf("got %v", err)
	}
	if b, _ := os.ReadFile(log); strings.Contains(string(b), "decommission") || strings.Contains(string(b), " rm ") {
		t.Fatalf("no broker should be asked to leave:\n%s", b)
	}
}

func TestRedpandaIsAskedAgainIfTheBrokerDoesNotLeave(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	if err := os.WriteFile(log, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	c := fakeDocker(t, `case "$*" in
*node_config) echo '{"node_id":4}';;
*brokers/4/decommission) echo asked >> `+log+`;;
*v1/brokers) [ $(grep -c asked `+log+`) -ge 2 ] && echo '[{"node_id":0}]' || echo '[{"node_id":0},{"node_id":4,"membership_status":"active"}]';;
esac`)
	if err := c.leaveRedpanda(context.Background(), catalog.Service{Name: "c", ShellService: "node1"}, "x"); err != nil {
		t.Fatal(err)
	}
}

func TestNodeShellShowsTheCommands(t *testing.T) {
	c := fakeDocker(t, `echo "$1 $2 $3 $4 $5"; shift 5; exec "$@"`)
	s := catalog.Service{Name: "c", ShellService: "node1", Env: []string{"A=b"}, Tools: []string{"one $PORT", "two 100%"}}
	cmd := c.NodeShell(s, Node{Name: "node2", Container: "labctl-c-node2-1"})
	cmd.Stdin = strings.NewReader("echo typed\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	want := "exec -it --env A=b labctl-c-node2-1\nManage it from here, for example with:\n  one $PORT\n  two 100%\ntyped\n"
	if string(out) != want {
		t.Fatalf("got %q, want %q", out, want)
	}
}

func TestMembersSeparatesNodesFromHelpers(t *testing.T) {
	c := fakeDocker(t, `case "$*" in
*" ps "*) echo '{"Name":"c-node2-1","Service":"node2","State":"exited"}
{"Name":"c-proxy-1","Service":"proxy","State":"running","Health":"healthy"}
{"Name":"c-node1-1","Service":"node1","State":"running","Health":"healthy"}';;
"exec -i c-node1-1 sh -c ask") echo primary;;
*) echo "unexpected: $*" >&2; exit 1;;
esac`)
	nodes, helpers, err := c.Members(context.Background(), catalog.Service{Name: "c", ShellService: "node1", Role: "ask"})
	if err != nil {
		t.Fatal(err)
	}
	want := []Node{{"node1", "c-node1-1", Ready, "primary"}, {"node2", "c-node2-1", Stopped, ""}}
	if !slices.Equal(nodes, want) || !slices.Equal(helpers, []Node{{"proxy", "c-proxy-1", Ready, ""}}) {
		t.Fatalf("got %+v and %+v", nodes, helpers)
	}
}

func TestPorts(t *testing.T) {
	got, err := fakeDocker(t, `echo '{"services":{"a":{"ports":[{"published":"9200","protocol":"tcp"},{"published":"53","protocol":"udp"}]},"b":{"ports":[{"published":"81"},{"target":5}]},"c":{}}}'`).
		Ports(context.Background(), svc)
	if err != nil || len(got) != 2 || got[0] != 81 || got[1] != 9200 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestPortsOfUnusedNodesDoNotCount(t *testing.T) {
	c := fakeDocker(t, `case "$1" in volume) ;; *) echo '{"services":{"node1":{"ports":[{"published":"1"}]},"node2":{"ports":[{"published":"2"}]},"node3":{"ports":[{"published":"3"}]}}}';; esac`)
	got, err := c.Ports(context.Background(), catalog.Service{Name: "c", Nodes: 2, MaxNodes: 5})
	if err != nil || len(got) != 2 || got[1] != 2 {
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

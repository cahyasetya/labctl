package tui

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/cahyasetya/labctl/internal/catalog"
	"github.com/cahyasetya/labctl/internal/compose"
	"github.com/cahyasetya/labctl/internal/engine"
)

type fake struct {
	pingErr, upErr error
	state          compose.State
	statusErrFor   string // service whose status cannot be read
	ups, downs     int
	resets         []string
	nodes, setTo   int
	details        map[string]engine.Details
	logs           chan string
	logCtx         context.Context
	changes        chan struct{}
	members        []compose.Node
	shellOn        string
	logsOf         string
}

func (f *fake) Ping(context.Context) error { return f.pingErr }
func (f *fake) Status(_ context.Context, s catalog.Service) (compose.State, error) {
	if s.Name == f.statusErrFor {
		return "", errors.New("no status")
	}
	return f.state, nil
}
func (f *fake) Up(context.Context, catalog.Service) error   { f.ups++; return f.upErr }
func (f *fake) Down(context.Context, catalog.Service) error { f.downs++; return nil }

func (f *fake) Reset(_ context.Context, s catalog.Service) error {
	f.resets = append(f.resets, s.Name)
	return nil
}
func (f *fake) Nodes(context.Context, catalog.Service) (int, error) { return f.nodes, nil }
func (f *fake) SetNodes(_ context.Context, _ catalog.Service, n int) error {
	f.setTo = n
	return nil
}
func (f *fake) Shell(s catalog.Service) *exec.Cmd { return exec.Command("true") }
func (f *fake) Members(context.Context, catalog.Service) ([]compose.Node, []compose.Node, error) {
	return f.members, []compose.Node{{Name: "proxy", State: compose.Ready}}, nil
}
func (f *fake) NodeShell(_ catalog.Service, n compose.Node) *exec.Cmd {
	f.shellOn = n.Name
	return exec.Command("true")
}
func (f *fake) Details(context.Context) (map[string]engine.Details, error) {
	return f.details, nil
}
func (f *fake) Changes() <-chan struct{} { return f.changes }
func (f *fake) Logs(ctx context.Context, _ catalog.Service, container string) (<-chan string, error) {
	f.logsOf = container
	f.logCtx = ctx
	return f.logs, nil
}

// loaded returns a model that has finished its first refresh.
func loaded(f *fake) Model {
	m := New(f, []catalog.Service{{Name: "one", Port: 1, ContainerPort: 1, URL: "one://{port}", Shell: []string{"sh"}}, {Name: "two", Port: 2}}, nil)
	m.copy = func(s string) tea.Cmd { return func() tea.Msg { return copiedMsg{text: s} } }
	m, _ = send(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = send(m, m.refresh(true)())
	m, _ = send(m, m.loadDetails())
	return m
}

func send(m Model, msg tea.Msg) (Model, tea.Cmd) {
	next, cmd := m.Update(msg)
	return next.(Model), cmd
}

func press(m Model, key rune) (Model, tea.Cmd) {
	return send(m, tea.KeyPressMsg{Code: key, Text: string(key)})
}

func wantScreen(t *testing.T, m Model, want string) {
	t.Helper()
	if got := m.render(); !strings.Contains(got, want) {
		t.Fatalf("missing %q in:\n%s", want, got)
	}
}

func TestQuitKey(t *testing.T) {
	_, cmd := press(loaded(&fake{}), 'q')
	if cmd == nil {
		t.Fatal("q should return a command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("q should quit")
	}
}

func TestCursorStaysInTheList(t *testing.T) {
	m := loaded(&fake{state: compose.Stopped})
	m, _ = press(m, 'k')
	wantScreen(t, m, "> one")
	for range 3 {
		m, _ = press(m, 'j')
	}
	wantScreen(t, m, "> two")
}

func TestStartIgnoresRepeatPresses(t *testing.T) {
	f := &fake{state: compose.Stopped}
	m, cmd := press(loaded(f), 's')
	wantScreen(t, m, "starting")
	if f.ups != 0 {
		t.Fatal("Update must not call Docker itself")
	}
	if _, again := press(m, 's'); again != nil {
		t.Fatal("a second press should do nothing")
	}
	m, _ = send(m, cmd())
	if f.ups != 1 || f.downs != 0 {
		t.Fatalf("ups %d, downs %d", f.ups, f.downs)
	}
	wantScreen(t, m, "starting")
}

func TestStopsARunningService(t *testing.T) {
	for _, state := range []compose.State{compose.Ready, compose.Starting, compose.Unhealthy} {
		f := &fake{state: state}
		m, cmd := press(loaded(f), 's')
		wantScreen(t, m, "stopping")
		cmd()
		if f.downs != 1 || f.ups != 0 {
			t.Fatalf("%s: ups %d, downs %d", state, f.ups, f.downs)
		}
	}
}

func TestFailedStartIsShownAndCanBeRetried(t *testing.T) {
	f := &fake{state: compose.Stopped, upErr: errors.New("port is already allocated")}
	m, cmd := press(loaded(f), 's')
	m, _ = send(m, cmd())
	wantScreen(t, m, "one: port is already allocated")
	wantScreen(t, m, "stopped")
	m, cmd = press(m, 's')
	if cmd == nil {
		t.Fatal("should be able to retry")
	}
	if strings.Contains(m.render(), "allocated") {
		t.Fatal("retrying should clear the old error")
	}
}

func TestOneBadStatusDoesNotHideTheOthers(t *testing.T) {
	m := loaded(&fake{state: compose.Ready, statusErrFor: "one"})
	wantScreen(t, m, "one: no status")
	wantScreen(t, m, "ready")
}

func TestDockerGoesAwayAndComesBack(t *testing.T) {
	f := &fake{state: compose.Ready}
	m := loaded(f)
	wantScreen(t, m, "ready")

	f.pingErr = errors.New("cannot connect")
	m, next := send(m, m.refresh(true)())
	wantScreen(t, m, "not running")
	if strings.Contains(m.render(), "ready") {
		t.Fatal("old states should not be shown")
	}
	if _, cmd := press(m, 's'); cmd != nil {
		t.Fatal("s should do nothing without Docker")
	}
	if next == nil {
		t.Fatal("should keep checking")
	}

	f.pingErr = nil
	m, _ = send(m, m.refresh(true)())
	wantScreen(t, m, "ready")
}

func TestResetNeedsConfirmation(t *testing.T) {
	f := &fake{state: compose.Ready}
	for _, key := range []rune{tea.KeyEnter, tea.KeyEscape, 'n', 'q', 'R'} {
		m, _ := press(loaded(f), 'R')
		wantScreen(t, m, "Reset one? This deletes all its data.")
		m, cmd := send(m, tea.KeyPressMsg{Code: key})
		if cmd != nil || m.resetting != "" {
			t.Fatalf("%q should cancel", key)
		}
	}
	m, _ := press(loaded(f), 'j')
	m, _ = press(m, 'R')
	m, cmd := press(m, 'y')
	wantScreen(t, m, "resetting")
	m, _ = send(m, cmd())
	if len(f.resets) != 1 || f.resets[0] != "two" {
		t.Fatalf("reset %v, want only two", f.resets)
	}
}

func TestURLAndMemoryUseLiveDetails(t *testing.T) {
	f := &fake{state: compose.Ready, details: map[string]engine.Details{
		"labctl-one": {Usage: engine.Usage{CPU: 12.34, Memory: 84 << 20, Network: true, NetIn: 3 << 10, DiskWrite: 12}, Ports: map[int]int{1: 5555}},
		"labctl-two": {Usage: engine.Usage{Memory: 1181116006}},
	}}
	m := loaded(f)
	wantScreen(t, m, "one://5555")
	wantScreen(t, m, "84M")
	wantScreen(t, m, "1.1G")
	m, cmd := press(m, 'c')
	m, _ = send(m, cmd())
	wantScreen(t, m, "Copied one://5555")
}

func TestShellNeedsARunningService(t *testing.T) {
	m, cmd := press(loaded(&fake{state: compose.Stopped}), 'e')
	if cmd != nil {
		t.Fatal("should not open a shell")
	}
	wantScreen(t, m, "Start one to open its shell")
	if _, cmd := press(loaded(&fake{state: compose.Ready}), 'e'); cmd == nil {
		t.Fatal("should open a shell")
	}
}

func TestNodeListOpensAShellOnTheSelectedNode(t *testing.T) {
	f := &fake{state: compose.Ready, members: []compose.Node{
		{Name: "node1", Container: "c1", State: compose.Ready, Role: "primary"},
		{Name: "node2", Container: "c2", State: compose.Ready, Role: "replica"},
		{Name: "node3", Container: "c3", State: compose.Stopped},
	}}
	m, cmd := send(loaded(f), tea.KeyPressMsg{Code: tea.KeyEnter})
	m, _ = send(m, cmd())
	for _, want := range []string{"one nodes", "node1", "primary", "replica", "proxy ready"} {
		wantScreen(t, m, want)
	}
	m, _ = press(m, 'j')
	// The same node stays selected when another appears above it.
	f.members = append([]compose.Node{{Name: "node0", Container: "c0", State: compose.Ready}}, f.members...)
	m, _ = send(m, m.loadNodes())
	if _, cmd := press(m, 'e'); cmd == nil || f.shellOn != "node2" {
		t.Fatalf("opened a shell on %q", f.shellOn)
	}
	m, _ = press(m, 'j')
	f.shellOn = ""
	if m, _ = press(m, 'e'); f.shellOn != "" {
		t.Fatal("a stopped node has no shell")
	}
	wantScreen(t, m, "node3 is stopped")
	// Its logs can still be read, and closing them goes back to the list.
	f.logs = make(chan string, 1)
	m, cmd = press(m, 'l')
	m, _ = send(m, cmd())
	if f.logsOf != "c3" {
		t.Fatalf("opened the logs of %q", f.logsOf)
	}
	wantScreen(t, m, "one node3 logs")
	m, _ = press(m, 'q')
	wantScreen(t, m, "CONTAINER")
	m, _ = press(m, 'q')
	wantScreen(t, m, "LOCAL ADDRESS")
	m, _ = send(m, nodesMsg{service: "one"}) // arrives late
	wantScreen(t, m, "LOCAL ADDRESS")
}

func TestNodeUsage(t *testing.T) {
	f := &fake{state: compose.Ready, members: []compose.Node{
		{Name: "node1", Container: "c1", State: compose.Ready},
		{Name: "node2", Container: "c2", State: compose.Stopped},
	}, details: map[string]engine.Details{"labctl-one": {Containers: map[string]engine.Usage{
		"c1": {CPU: 150, Memory: 5 << 20, DiskRead: 2 << 10}, "c2": {CPU: 7, Memory: 9 << 20},
	}}}}
	m, cmd := send(loaded(f), tea.KeyPressMsg{Code: tea.KeyEnter})
	m, _ = send(m, cmd())
	for _, want := range []string{"150.0%", "5M", "node1  Disk: read 2K/s, write 0B/s"} {
		wantScreen(t, m, want)
	}
	if s := m.render(); strings.Contains(s, "9M") || strings.Contains(s, "Network:") {
		t.Fatalf("shows usage of a stopped node, or a network the node does not have:\n%s", s)
	}
}

func TestShellExitCodes(t *testing.T) {
	for code, reported := range map[int]bool{0: false, 1: false, 130: false, 126: true} {
		err := exec.Command("sh", "-c", fmt.Sprintf("exit %d", code)).Run()
		m, _ := send(loaded(&fake{}), shellMsg{"one", err})
		if got := m.actionErr != nil; got != reported {
			t.Errorf("exit %d: reported %v, want %v", code, got, reported)
		}
	}
}

func TestLogsFollowScrollAndClose(t *testing.T) {
	f := &fake{state: compose.Ready, logs: make(chan string, 200)}
	m, cmd := press(loaded(f), 'l')
	m, cmd = send(m, cmd())
	for i := range 100 {
		f.logs <- fmt.Sprintf("\x1b[31mline-%03d\x1b[0m\r", i)
	}
	m, cmd = send(m, cmd())
	wantScreen(t, m, "line-099")
	wantScreen(t, m, "following")

	m, _ = press(m, 'k')
	before := strings.Join(m.logs.visible(80, 20), "\n")
	f.logs <- "line-100"
	m, cmd = send(m, cmd())
	if after := strings.Join(m.logs.visible(80, 20), "\n"); after != before {
		t.Fatalf("new lines moved the view:\n%s", after)
	}
	m, _ = press(m, 'g')
	if rows := m.logs.visible(80, 20); rows[0] != "line-000" || len(rows) != 20 {
		t.Fatalf("g should fill the screen from the start, got %q", rows)
	}
	m, _ = press(m, 'G')
	wantScreen(t, m, "line-100")

	m, _ = press(m, 'q')
	if f.logCtx.Err() == nil {
		t.Fatal("closing should cancel the log stream")
	}
	wantScreen(t, m, "SERVICE")
	close(f.logs)
	if _, next := send(m, cmd()); next != nil {
		t.Fatal("a closed view should stop reading")
	}
}

func TestLongLogLinesWrap(t *testing.T) {
	l := newLogView(1, "one")
	l.lines = []string{"first", "abcdefghij"}
	if got := strings.Join(l.visible(4, 3), "|"); got != "abcd|efgh|ij" {
		t.Fatal(got)
	}
}

func TestOldStatusIsDroppedAfterAnAction(t *testing.T) {
	f := &fake{state: compose.Stopped}
	m := loaded(f)
	old := m.refresh(true)() // asked before the service started
	m, cmd := press(m, 's')
	f.state = compose.Ready
	m, refresh := send(m, cmd())
	m, _ = send(m, refresh())
	wantScreen(t, m, "ready")
	m, next := send(m, old)
	if m.states["one"] != compose.Ready {
		t.Fatal("an old result replaced a newer one")
	}
	if next == nil {
		t.Fatal("the periodic refresh should go on")
	}
}

func TestServiceWithoutURLOrShell(t *testing.T) {
	m, _ := press(loaded(&fake{state: compose.Running}), 'j')
	wantScreen(t, m, "running")
	for _, key := range []rune{'c', 'e'} {
		after, cmd := press(m, key)
		if cmd != nil {
			t.Fatalf("%c should do nothing", key)
		}
		wantScreen(t, after, "is set for two; add one in the config file")
	}
}

func TestHelpListsEveryKey(t *testing.T) {
	m, _ := press(loaded(&fake{}), '?')
	for _, b := range append(listKeys(), logKeys()...) {
		wantScreen(t, m, b.help)
	}
	m, cmd := press(m, 'q')
	if cmd != nil {
		t.Fatal("a key should only close the help")
	}
	wantScreen(t, m, "SERVICE")
}

func TestConfigErrorIsShown(t *testing.T) {
	m := New(&fake{}, nil, errors.New("config: bad: file is missing"))
	wantScreen(t, m, "config: bad: file is missing")
	for _, key := range "slecRjk" { // must not crash on an empty list
		m, _ = press(m, key)
	}
}

func TestLocalAddressIsShown(t *testing.T) {
	m := loaded(&fake{state: compose.Ready})
	wantScreen(t, m, "127.0.0.1:2 ") // also for services that are not selected
	wantScreen(t, m, "\nLocal apps connect to: ")
	wantScreen(t, m, "one://1")
	wantScreen(t, loaded(&fake{state: compose.Stopped}), "\nOnce started, local apps connect to: ")
}

func TestNumberOfNodes(t *testing.T) {
	cluster := func(f *fake) Model {
		m := New(f, []catalog.Service{{Name: "c", Nodes: 3, MaxNodes: 5}}, nil)
		m, _ = send(m, m.refresh(true)())
		m, _ = press(m, 'n')
		return m
	}

	// Not created yet: only changes what the first start does.
	f := &fake{state: compose.Stopped}
	m, cmd := press(cluster(f), '4')
	if cmd != nil {
		t.Fatal("nothing to resize yet")
	}
	wantScreen(t, m, "c will start with 4 nodes")
	wantScreen(t, m, "4 nodes, press n to change")
	if m.services[0].Nodes != 4 {
		t.Fatal("the start should use 4")
	}

	for key, want := range map[rune]int{'5': 5, '2': 2, '3': 0, '0': 0, '6': 0, 'x': 0} {
		f = &fake{state: compose.Ready, nodes: 3}
		m, cmd = press(cluster(f), key)
		if cmd != nil {
			wantScreen(t, m, "resizing")
			cmd()
		}
		if f.setTo != want || m.sizing != "" {
			t.Errorf("%c: set to %d, want %d", key, f.setTo, want)
		}
	}

	wantScreen(t, cluster(&fake{state: compose.Stopped, nodes: 3}), "Start c first")
	wantScreen(t, cluster(&fake{state: compose.Starting, nodes: 3}), "Wait until c is ready")
	m, _ = press(loaded(&fake{state: compose.Ready}), 'n')
	wantScreen(t, m, "The number of nodes of one cannot change")
}

func TestEveryBrokerIsListed(t *testing.T) {
	f := &fake{state: compose.Ready, nodes: 3, details: map[string]engine.Details{"labctl-c": {Ports: map[int]int{9092: 9094}}}}
	m := New(f, []catalog.Service{{Name: "c", Port: 9092, ContainerPort: 9092, URL: "localhost:{port}", Nodes: 1, MaxNodes: 5, PortPerNode: true}}, nil)
	m.copy = func(s string) tea.Cmd { return func() tea.Msg { return copiedMsg{text: s} } }
	m, _ = send(m, m.refresh(true)())
	m, _ = send(m, m.loadDetails())
	wantScreen(t, m, "127.0.0.1:9092-9094")
	m, cmd := press(m, 'c')
	m, _ = send(m, cmd())
	wantScreen(t, m, "Copied localhost:9092,localhost:9093,localhost:9094")
}

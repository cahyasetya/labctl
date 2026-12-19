package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/cahyasetya/labctl/internal/compose"
	"github.com/cahyasetya/labctl/internal/engine"
)

func TestArea(t *testing.T) {
	// Two values to a character, from the bottom up, ending at the right.
	if got := strings.Join(area([]float64{0, 4, 8}, 3, 2, 8), "|"); got != "  ⡇| ⢀⣷" && got != "  ⢸| ⢀⣿" {
		t.Errorf("got %q", got)
	}
	for _, row := range area(make([]float64, 100), 5, 3, 1) {
		if ansi.StringWidth(row) != 5 {
			t.Errorf("wrong width: %q", row)
		}
	}
}

// wantText looks for text whatever its style.
func wantText(t *testing.T, m Model, want string) {
	t.Helper()
	if s := ansi.Strip(m.render()); !strings.Contains(s, want) {
		t.Fatalf("missing %q in:\n%s", want, s)
	}
}

func dashboardModel(t *testing.T) (*fake, Model) {
	t.Helper()
	f := &fake{state: compose.Ready, details: map[string]engine.Details{
		"labctl-one": {Usage: engine.Usage{CPU: 30, Memory: 100 << 20, Network: true, NetIn: 5 << 10, Processes: 7, Cores: 8, MemoryLimit: 8 << 30},
			Containers: map[string]engine.Usage{
				"labctl-one-node1-1": {CPU: 10, Memory: 60 << 20, Network: true},
				"labctl-one-node2-1": {CPU: 20, Memory: 40 << 20},
			}},
		"labctl-two": {Usage: engine.Usage{CPU: 50, Memory: 50 << 20}, Containers: map[string]engine.Usage{"labctl-two-two-1": {CPU: 50, Memory: 50 << 20}}},
		"unrelated":  {Usage: engine.Usage{CPU: 500, Memory: 50 << 20}},
	}}
	m, _ := press(loaded(f), 'd')
	return f, m
}

func TestDashboard(t *testing.T) {
	f, m := dashboardModel(t)
	for _, want := range []string{"8 cores, up to 8.0G", "Graphs: one", "CPU  30.0%", "Network in  5K/s", "80.0%", "150M"} {
		wantText(t, m, want)
	}
	// Busiest first, with the same one selected.
	m, _ = press(m, 'o')
	if s := ansi.Strip(m.render()); strings.Index(s, "  two ") > strings.Index(s, "> one ") || !strings.Contains(s, "> one ") {
		t.Fatalf("not ordered by CPU:\n%s", s)
	}
	m, _ = send(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	for _, want := range []string{"dashboard  one", "all of it", "node1", "node2"} {
		wantText(t, m, want)
	}
	m, _ = press(m, 'j')
	wantText(t, m, "Graphs: node2")
	wantText(t, m, "uses another container's")
	m, _ = press(m, 'q')
	wantText(t, m, "Graphs: one")

	// When the selected service stops, the rest is shown.
	delete(f.details, "labctl-one")
	m, _ = send(m, detailsMsg(f.details))
	wantText(t, m, "Graphs: all services")
	m, _ = send(m, detailsMsg(nil)) // Docker did not answer once
	wantText(t, m, "Graphs: all services")
	m, _ = send(m, detailsMsg(map[string]engine.Details{"labctl-two": {}}))
	wantText(t, m, "Waiting for numbers")
	m, _ = send(m, detailsMsg(map[string]engine.Details{}))
	wantText(t, m, "Nothing is running")
	m, _ = press(m, 'q')
	wantText(t, m, "LOCAL ADDRESS")
}

func TestDashboardOfANode(t *testing.T) {
	f, m := dashboardModel(t)
	f.members = []compose.Node{
		{Name: "node1", Container: "labctl-one-node1-1", State: compose.Ready},
		{Name: "node2", Container: "labctl-one-node2-1", State: compose.Ready},
		{Name: "node3", Container: "labctl-one-node3-1", State: compose.Stopped},
	}
	m, _ = press(m, 'q')
	m, cmd := send(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m, _ = send(m, cmd())
	m, _ = press(m, 'j')
	m, _ = press(m, 'd')
	wantText(t, m, "Graphs: node2")
	wantText(t, m, "CPU  20.0%")
	m, _ = press(m, 'q') // back to the list, with the same node selected
	wantText(t, m, "one nodes")
	wantText(t, m, "> node2")
	m, _ = press(m, 'j')
	m, _ = press(m, 'd')
	wantText(t, m, "node3 is stopped")
}

func TestDashboardFitsTheScreen(t *testing.T) {
	f, m := dashboardModel(t)
	for range maxSamples + 50 {
		m.record(time.Now(), f.details)
	}
	if n := len(m.history[allServices]); n != maxSamples {
		t.Errorf("kept %d samples", n)
	}
	for _, size := range [][2]int{{80, 24}, {100, 30}, {110, 24}, {200, 60}} {
		m, _ := send(m, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		lines := strings.Split(strings.TrimSuffix(m.render(), "\n"), "\n")
		if len(lines) > size[1] {
			t.Errorf("%v: %d lines", size, len(lines))
		}
		for _, l := range lines {
			if w := ansi.StringWidth(l); w > size[0] {
				t.Errorf("%v: %d wide: %q", size, w, l)
			}
		}
	}
}

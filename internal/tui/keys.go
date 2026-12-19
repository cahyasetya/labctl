package tui

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	tea "charm.land/bubbletea/v2"

	"github.com/cahyasetya/labctl/internal/catalog"
	"github.com/cahyasetya/labctl/internal/compose"
)

// binding ties keys to what they do. The footer and the help screen are made
// from the same bindings that handle the keys.
type binding struct {
	keys []string
	hint string // for the footer; may be empty
	help string
	do   func(Model) (tea.Model, tea.Cmd)
}

func listKeys() []binding {
	return []binding{
		{[]string{"up", "k"}, "", "select the service above", func(m Model) (tea.Model, tea.Cmd) {
			m.cursor = max(m.cursor-1, 0)
			return m, nil
		}},
		{[]string{"down", "j"}, "", "select the service below", func(m Model) (tea.Model, tea.Cmd) {
			m.cursor = max(min(m.cursor+1, len(m.services)-1), 0)
			return m, nil
		}},
		{[]string{"enter"}, "[enter] nodes", "list the service's nodes, to open a shell on one", Model.openNodes},
		{[]string{"d"}, "[d]ashboard", "show live graphs of what services use", Model.openDashboard},
		{[]string{"s"}, "[s]tart/stop", "start or stop the service", Model.toggle},
		{[]string{"l"}, "[l]ogs", "follow the service's logs", Model.openLogs},
		{[]string{"e"}, "[e]xec", "open the service's client, such as psql", Model.openShell},
		{[]string{"c"}, "[c]opy", "copy the connection URL", Model.copyURL},
		{[]string{"R"}, "[R]eset", "delete the service's containers and data, after you confirm", Model.askReset},
		{[]string{"n"}, "", "change a cluster's number of nodes", Model.askNodes},
		{[]string{"E"}, "[E]dit config", "edit the config file: memory, CPU cores, ports, images and your own services", Model.editConfig},
		{[]string{"?"}, "[?] help", "show this help", func(m Model) (tea.Model, tea.Cmd) {
			m.help = true
			return m, nil
		}},
		{[]string{"q", "ctrl+c"}, "[q]uit", "quit; services keep running", func(m Model) (tea.Model, tea.Cmd) {
			return m, tea.Quit
		}},
	}
}

func logKeys() []binding {
	scroll := func(by func(Model) int) func(Model) (tea.Model, tea.Cmd) {
		return func(m Model) (tea.Model, tea.Cmd) {
			m.logs.scroll(by(m))
			return m, nil
		}
	}
	return []binding{
		{[]string{"up", "k"}, "[↑/↓] scroll", "scroll up", scroll(func(Model) int { return 1 })},
		{[]string{"down", "j"}, "", "scroll down", scroll(func(Model) int { return -1 })},
		{[]string{"pgup", "b"}, "[b/f] page", "page up", scroll(Model.logRows)},
		{[]string{"pgdown", "f", "space"}, "", "page down", scroll(func(m Model) int { return -m.logRows() })},
		{[]string{"g", "home"}, "[g] oldest", "go to the oldest line", scroll(func(m Model) int { return len(m.logs.lines) })},
		{[]string{"G", "end"}, "[G] follow", "go to the newest line and follow", scroll(func(m Model) int { return -len(m.logs.lines) })},
		{[]string{"q", "esc", "l"}, "[q] back", "go back", func(m Model) (tea.Model, tea.Cmd) {
			m.logs.cancel()
			m.logs = nil
			return m, nil
		}},
	}
}

func (m Model) key(key string) (tea.Model, tea.Cmd) {
	if key == "ctrl+c" {
		return m, tea.Quit
	}
	m.notice = ""
	if m.help {
		m.help = false
		return m, nil
	}
	if names := m.restarting; len(names) > 0 {
		m.restarting = nil
		if key == "y" {
			return m.restart(names)
		}
		m.notice = "The new settings apply at the next start"
		return m, nil
	}
	if name := m.resetting; name != "" {
		m.resetting = ""
		if s := m.services[m.cursor]; key == "y" && s.Name == name {
			return m.run(s, "resetting", m.client.Reset, compose.Stopped)
		}
		return m, nil
	}
	if name := m.sizing; name != "" {
		m.sizing = ""
		if n, err := strconv.Atoi(key); err == nil && m.services[m.cursor].Name == name {
			return m.setNodes(n)
		}
		return m, nil
	}
	bindings := listKeys()
	if m.logs != nil {
		bindings = logKeys()
	} else if m.dash != nil {
		bindings = dashboardKeys()
	} else if m.list != nil {
		bindings = nodeKeys()
	}
	for _, b := range bindings {
		if slices.Contains(b.keys, key) {
			return b.do(m)
		}
	}
	return m, nil
}

// selected returns the service under the cursor and its state. It is not ok
// while the state is unknown.
func (m Model) selected() (s catalog.Service, state compose.State, ok bool) {
	if len(m.services) == 0 {
		return s, "", false
	}
	s = m.services[m.cursor]
	state, ok = m.states[s.Name]
	return s, state, ok
}

func running(state compose.State) bool {
	return state != compose.Stopped && state != compose.Failed
}

func (m Model) toggle() (tea.Model, tea.Cmd) {
	s, state, ok := m.selected()
	if !ok {
		return m, nil
	}
	if running(state) {
		return m.run(s, "stopping", m.client.Down, compose.Stopped)
	}
	return m.run(s, "starting", m.client.Up, compose.Starting)
}

func (m Model) askReset() (tea.Model, tea.Cmd) {
	if s, _, ok := m.selected(); ok && m.busy[s.Name] == "" {
		m.resetting = s.Name
	}
	return m, nil
}

func (m Model) askNodes() (tea.Model, tea.Cmd) {
	s, state, ok := m.selected()
	switch {
	case !ok || m.busy[s.Name] != "":
	case s.MaxNodes == 0:
		m.notice = "The number of nodes of " + s.Name + " cannot change"
	case m.nodes[s.Name] > 0 && !running(state):
		m.notice = "Start " + s.Name + " first; its nodes have to pass data to each other"
	case state == compose.Starting:
		m.notice = "Wait until " + s.Name + " is ready"
	default:
		m.sizing = s.Name
	}
	return m, nil
}

func (m Model) setNodes(n int) (tea.Model, tea.Cmd) {
	s := &m.services[m.cursor]
	if n < 1 || n > s.MaxNodes {
		m.notice = fmt.Sprintf("%s can have 1 to %d nodes", s.Name, s.MaxNodes)
		return m, nil
	}
	have := m.nodes[s.Name]
	if have == 0 {
		s.Nodes = n
		m.notice = fmt.Sprintf("%s will start with %s", s.Name, countNodes(n))
		return m, nil
	}
	if n == have {
		return m, nil
	}
	result := compose.Ready
	if n > have {
		result = compose.Starting
	}
	return m.run(*s, "resizing", func(ctx context.Context, s catalog.Service) error {
		return m.client.SetNodes(ctx, s, n)
	}, result)
}

func countNodes(n int) string {
	if n == 1 {
		return "1 node"
	}
	return fmt.Sprintf("%d nodes", n)
}

func (m Model) openLogs() (tea.Model, tea.Cmd) {
	s, _, ok := m.selected()
	if !ok {
		return m, nil
	}
	m.actionErr = nil
	m.seq++ // also a unique number for the view
	m.logs = newLogView(m.seq, s.Name)
	return m, m.logs.open(m.client, s, "")
}

func (m Model) openShell() (tea.Model, tea.Cmd) {
	s, state, ok := m.selected()
	switch {
	case !ok || m.busy[s.Name] != "":
		return m, nil
	case len(s.Shell) == 0:
		m.notice = "No shell is set for " + s.Name + "; add one in the config file"
		return m, nil
	case !running(state):
		m.notice = "Start " + s.Name + " to open its shell"
		return m, nil
	}
	m.actionErr = nil
	return m, tea.ExecProcess(m.client.Shell(s), func(err error) tea.Msg { return shellMsg{s.Name, err} })
}

func (m Model) copyURL() (tea.Model, tea.Cmd) {
	if len(m.services) == 0 {
		return m, nil
	}
	s := m.services[m.cursor]
	if s.URL == "" {
		m.notice = "No URL is set for " + s.Name + "; add one in the config file"
		return m, nil
	}
	return m, m.copy(s.Addresses(m.port(s), m.nodeCount(s)))
}

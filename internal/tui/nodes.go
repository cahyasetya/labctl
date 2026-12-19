package tui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/cahyasetya/labctl/internal/catalog"
	"github.com/cahyasetya/labctl/internal/compose"
)

// nodeList is the view of one service's nodes.
type nodeList struct {
	service        catalog.Service
	nodes, helpers []compose.Node
	cursor         int
	loaded         bool
	err            error
}

type nodesMsg struct {
	service        string
	nodes, helpers []compose.Node
	err            error
}

func nodeKeys() []binding {
	move := func(by int) func(Model) (tea.Model, tea.Cmd) {
		return func(m Model) (tea.Model, tea.Cmd) {
			l := *m.list
			l.cursor = max(min(l.cursor+by, len(l.nodes)-1), 0)
			m.list = &l
			return m, nil
		}
	}
	return []binding{
		{[]string{"up", "k"}, "", "select the node above", move(-1)},
		{[]string{"down", "j"}, "", "select the node below", move(1)},
		{[]string{"e", "enter"}, "[e]xec shell", "open a shell on the node, with its admin tools", Model.openNodeShell},
		{[]string{"l"}, "[l]ogs", "follow the node's logs", Model.openNodeLogs},
		{[]string{"d"}, "[d]ashboard", "show live graphs of what the node uses", Model.openNodeDashboard},
		{[]string{"q", "esc"}, "[q] back", "go back to the services", func(m Model) (tea.Model, tea.Cmd) {
			m.list = nil
			return m, nil
		}},
	}
}

func (m Model) openNodes() (tea.Model, tea.Cmd) {
	s, _, ok := m.selected()
	if !ok {
		return m, nil
	}
	m.actionErr = nil
	m.list = &nodeList{service: s}
	return m, m.loadNodes
}

func (m Model) loadNodes() tea.Msg {
	s := m.list.service
	nodes, helpers, err := m.client.Members(context.Background(), s)
	return nodesMsg{s.Name, nodes, helpers, err}
}

// with returns the list with new contents and the same node selected.
func (l nodeList) with(msg nodesMsg) *nodeList {
	selected := ""
	if l.cursor < len(l.nodes) {
		selected = l.nodes[l.cursor].Container
	}
	l.loaded, l.err = true, msg.err
	if msg.err != nil {
		return &l
	}
	l.nodes, l.helpers = msg.nodes, msg.helpers
	l.cursor = max(min(l.cursor, len(l.nodes)-1), 0)
	for i, n := range l.nodes {
		if n.Container == selected {
			l.cursor = i
		}
	}
	return &l
}

func (m Model) openNodeShell() (tea.Model, tea.Cmd) {
	l := m.list
	if l.cursor >= len(l.nodes) {
		return m, nil
	}
	n := l.nodes[l.cursor]
	if !running(n.State) {
		m.notice = n.Name + " is " + string(n.State) + ", so it has no shell"
		return m, nil
	}
	m.actionErr = nil
	return m, tea.ExecProcess(m.client.NodeShell(l.service, n), func(err error) tea.Msg { return shellMsg{l.service.Name, err} })
}

// openNodeDashboard keeps the list open below the dashboard, to go back to.
func (m Model) openNodeDashboard() (tea.Model, tea.Cmd) {
	l := m.list
	if l.cursor >= len(l.nodes) {
		return m, nil
	}
	n := l.nodes[l.cursor]
	if !running(n.State) {
		m.notice = n.Name + " is " + string(n.State) + ", so it uses nothing"
		return m, nil
	}
	m.dash = &dashboard{service: &l.service, selected: containerKey + n.Container}
	return m, nil
}

// openNodeLogs also works for a stopped node, to see why it stopped.
func (m Model) openNodeLogs() (tea.Model, tea.Cmd) {
	l := m.list
	if l.cursor >= len(l.nodes) {
		return m, nil
	}
	n := l.nodes[l.cursor]
	m.actionErr = nil
	m.seq++ // also a unique number for the view
	m.logs = newLogView(m.seq, l.service.Name+" "+n.Name)
	return m, m.logs.open(m.client, l.service, n.Container)
}

func (m Model) renderNodes() string {
	l := m.list
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s\n\n", bold.Render(l.service.Name+" nodes"), m.status(l.service.Name))
	switch {
	case len(l.nodes) > 0:
		used := m.details[l.service.Project()].Containers
		b.WriteString(faint.Render(fmt.Sprintf("  %-10s %-11s %-8s %-6s %-5s %s", "NODE", "STATUS", "ROLE", "CPU", "MEM", "CONTAINER")) + "\n")
		for i, n := range l.nodes {
			cursor := " "
			if i == l.cursor {
				cursor = ">"
			}
			role := n.Role
			if role == "" {
				role = "-"
			}
			cpu, memory := usage(used[n.Container], n.State)
			fmt.Fprintf(&b, "%s %-10s %s %-8s %-6s %-5s %s\n", cursor, n.Name, colored(n.State), role, cpu, memory, n.Container)
		}
		if n := l.nodes[l.cursor]; traffic(used[n.Container], n.State) != "" {
			b.WriteString("\n" + n.Name + "  " + traffic(used[n.Container], n.State) + "\n")
		}
	case !l.loaded:
		b.WriteString(faint.Render("Loading") + "\n")
	case l.err == nil:
		b.WriteString("It has no nodes while it is stopped. Go back and press s to start it.\n")
	}
	if len(l.helpers) > 0 {
		var all []string
		for _, h := range l.helpers {
			all = append(all, h.Name+" "+string(h.State))
		}
		b.WriteString("\n" + faint.Render("Started and stopped with them: "+strings.Join(all, ", ")) + "\n")
	}
	for _, err := range []error{l.err, m.actionErr} {
		if err != nil {
			b.WriteString("\n" + red.Width(m.width).Render(err.Error()) + "\n")
		}
	}
	if m.notice != "" {
		b.WriteString("\n" + m.notice + "\n")
	}
	return b.String() + "\n" + faint.Render(hints(nodeKeys())) + "\n"
}

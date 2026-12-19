package tui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/cahyasetya/labctl/internal/catalog"
	"github.com/cahyasetya/labctl/internal/compose"
	"github.com/cahyasetya/labctl/internal/engine"
)

var (
	bold   = lipgloss.NewStyle().Bold(true)
	faint  = lipgloss.NewStyle().Faint(true)
	green  = lipgloss.NewStyle().Foreground(lipgloss.Green)
	yellow = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
	red    = lipgloss.NewStyle().Foreground(lipgloss.Red)
)

func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

func (m Model) render() string {
	if m.help {
		return renderHelp()
	}
	if m.logs != nil {
		return m.renderLogs()
	}
	if m.dash != nil {
		return m.renderDashboard()
	}
	if m.list != nil {
		return m.renderNodes()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s  docker: %s\n\n", bold.Render("labctl"), m.dockerStatus())
	b.WriteString(faint.Render(fmt.Sprintf("  %-14s %-11s %-21s %-6s %s", "SERVICE", "STATUS", "LOCAL ADDRESS", "CPU", "MEM")) + "\n")
	for i, s := range m.services {
		cursor := " "
		if i == m.cursor {
			cursor = ">"
		}
		cpu, memory := usage(m.details[s.Project()].Usage, m.states[s.Name])
		address := "-"
		if p := m.port(s); p != 0 {
			address = "127.0.0.1:" + strconv.Itoa(p)
			if n := m.nodeCount(s); s.PortPerNode && n > 1 {
				address += "-" + strconv.Itoa(p+n-1)
			}
		}
		fmt.Fprintf(&b, "%s %-14s %s %-21s %-6s %s\n", cursor, s.Name, m.status(s.Name), address, cpu, memory)
	}
	if len(m.services) > 0 {
		b.WriteString(m.renderSelected(m.services[m.cursor]))
	}
	for _, err := range []error{m.actionErr, m.statusErr, m.configErr} {
		if err != nil {
			b.WriteString("\n" + red.Width(m.width).Render(err.Error()) + "\n")
		}
	}
	if m.notice != "" {
		b.WriteString("\n" + m.notice + "\n")
	}
	help := hints(listKeys())
	if m.resetting != "" {
		b.WriteString("\n" + yellow.Render("Reset "+m.resetting+"? This deletes all its data.") + "\n")
		help = "[y] reset  [any other key] cancel"
	}
	if len(m.restarting) > 0 {
		b.WriteString("\n" + yellow.Width(m.width).Render("Restart "+strings.Join(m.restarting, ", ")+" to use the new settings? Data is kept.") + "\n")
		help = "[y] restart  [any other key] later"
	}
	if m.sizing != "" {
		s := m.services[m.cursor]
		b.WriteString("\n" + yellow.Render(fmt.Sprintf("How many nodes should %s have? Each can use up to %s.", s.Name, cmp.Or(s.Memory, "750M"))) + "\n")
		help = fmt.Sprintf("[1-%d] set  [any other key] cancel", s.MaxNodes)
	}
	b.WriteString("\n" + faint.Width(m.width).Render(help) + "\n")
	return b.String()
}

// renderSelected tells how to reach the selected service.
func (m Model) renderSelected(s catalog.Service) string {
	var b strings.Builder
	if s.URL != "" {
		label := "Local apps connect to"
		if state, known := m.states[s.Name]; known && !running(state) {
			label = "Once started, local apps connect to"
		}
		fmt.Fprintf(&b, "\n%s: %s\n", label, bold.Render(s.Addresses(m.port(s), m.nodeCount(s))))
		if s.Note != "" {
			b.WriteString(faint.Render(s.Advice(m.port(s))) + "\n")
		}
	}
	if t := traffic(m.details[s.Project()].Usage, m.states[s.Name]); t != "" {
		b.WriteString(t + "\n")
	}
	if l := limits(s); l != "" {
		b.WriteString(l + ", press E to change\n")
	}
	if s.MaxNodes > 0 {
		fmt.Fprintf(&b, "%s, press n to change\n", countNodes(m.nodeCount(s)))
	}
	return b.String()
}

func hints(bindings []binding) string {
	var all []string
	for _, b := range bindings {
		if b.hint != "" {
			all = append(all, b.hint)
		}
	}
	return strings.Join(all, "  ")
}

func renderHelp() string {
	var b strings.Builder
	for _, part := range []struct {
		title string
		keys  []binding
	}{{"Services", listKeys()}, {"Nodes", nodeKeys()}, {"Dashboard", dashboardKeys()}, {"Logs", logKeys()}} {
		b.WriteString(bold.Render(part.title) + "\n")
		for _, k := range part.keys {
			fmt.Fprintf(&b, "  %-18s %s\n", strings.Join(k.keys, ", "), k.help)
		}
		b.WriteString("\n")
	}
	return b.String() + faint.Render("[any key] back")
}

// logRows is how many rows the log view has for log lines.
func (m Model) logRows() int { return max(m.height-4, 1) }

func (m Model) renderLogs() string {
	l := m.logs
	state := green.Render("following")
	switch {
	case l.err != nil:
		state = red.Render(l.err.Error())
	case l.back > 0:
		state = yellow.Render(fmt.Sprintf("%d newer lines below", l.back))
	case l.ended:
		state = faint.Render("log ended")
	}
	rows := l.visible(m.width, m.logRows())
	for len(rows) < m.logRows() {
		rows = append(rows, "")
	}
	return fmt.Sprintf("%s  %s\n\n%s\n\n%s", bold.Render(l.title+" logs"), state, strings.Join(rows, "\n"),
		faint.Render(hints(logKeys())))
}

func (m Model) dockerStatus() string {
	switch {
	case !m.checked:
		return faint.Render("checking")
	case m.dockerErr == nil:
		return green.Render("running")
	case errors.Is(m.dockerErr, exec.ErrNotFound):
		return red.Render("not installed")
	case errors.Is(m.dockerErr, context.DeadlineExceeded):
		return red.Render("not responding")
	}
	return red.Render("not running")
}

func (m Model) status(name string) string {
	if m.busy[name] != "" {
		return yellow.Render(fmt.Sprintf("%-11s", m.busy[name]))
	}
	return colored(m.states[name])
}

// colored is a state as it appears in a list.
func colored(state compose.State) string {
	text, style := string(state), faint
	switch state {
	case compose.Ready, compose.Running:
		style = green
	case compose.Starting:
		style = yellow
	case compose.Unhealthy, compose.Failed:
		style = red
	case "":
		text = "-"
	}
	return style.Render(fmt.Sprintf("%-11s", text))
}

// usage returns the CPU and memory columns. A dash means not known.
func usage(u engine.Usage, state compose.State) (cpu, memory string) {
	if u.Memory == 0 || state == compose.Stopped {
		return "-", "-"
	}
	return fmt.Sprintf("%.1f%%", u.CPU), size(u.Memory)
}

// traffic describes network and disk use, or is empty if it is not known.
func traffic(u engine.Usage, state compose.State) string {
	if u.Memory == 0 || state == compose.Stopped {
		return ""
	}
	disk := fmt.Sprintf("Disk: read %s/s, write %s/s", size(u.DiskRead), size(u.DiskWrite))
	if !u.Network {
		return disk
	}
	return fmt.Sprintf("Network: in %s/s, out %s/s   %s", size(u.NetIn), size(u.NetOut), disk)
}

func size(bytes uint64) string {
	switch {
	case bytes >= 1<<30:
		return fmt.Sprintf("%.1fG", float64(bytes)/(1<<30))
	case bytes >= 1<<20:
		return fmt.Sprintf("%dM", bytes>>20)
	case bytes >= 1<<10:
		return fmt.Sprintf("%dK", bytes>>10)
	}
	return fmt.Sprintf("%dB", bytes)
}

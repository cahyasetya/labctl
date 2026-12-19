package tui

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/cahyasetya/labctl/internal/compose"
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
	if m.logs != nil {
		return m.renderLogs()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s  docker: %s\n\n", bold.Render("labctl"), m.dockerStatus())
	b.WriteString(faint.Render(fmt.Sprintf("  %-14s %-11s %-7s %s", "SERVICE", "STATUS", "PORT", "MEM")) + "\n")
	for i, s := range m.services {
		cursor := " "
		if i == m.cursor {
			cursor = ">"
		}
		memory := "-"
		if d := m.details[s.Project()]; d.Memory > 0 && m.states[s.Name] != compose.Stopped {
			memory = size(d.Memory)
		}
		fmt.Fprintf(&b, "%s %-14s %s %-7d %s\n", cursor, s.Name, m.status(s.Name), m.port(s), memory)
	}
	if len(m.services) > 0 {
		s := m.services[m.cursor]
		b.WriteString("\n" + s.Address(m.port(s)) + "\n")
	}
	for _, err := range []error{m.actionErr, m.statusErr} {
		if err != nil {
			b.WriteString("\n" + red.Width(m.width).Render(err.Error()) + "\n")
		}
	}
	if m.notice != "" {
		b.WriteString("\n" + m.notice + "\n")
	}
	help := "[s]tart/stop  [l]ogs  [e]xec shell  [c]opy URL  [R]eset  [q]uit"
	if m.resetting != "" {
		b.WriteString("\n" + yellow.Render("Reset "+m.resetting+"? This deletes all its data.") + "\n")
		help = "[y] reset  [any other key] cancel"
	}
	b.WriteString("\n" + faint.Render(help) + "\n")
	return b.String()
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
	return fmt.Sprintf("%s  %s\n\n%s\n\n%s", bold.Render(l.service+" logs"), state, strings.Join(rows, "\n"),
		faint.Render("[↑/↓ PgUp/PgDn] scroll  [g] oldest  [G] follow  [q] back"))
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
	text, style := string(m.states[name]), faint
	switch m.states[name] {
	case compose.Ready:
		style = green
	case compose.Starting:
		style = yellow
	case compose.Unhealthy, compose.Failed:
		style = red
	}
	if m.busy[name] != "" {
		text, style = m.busy[name], yellow
	}
	if text == "" {
		text = "-"
	}
	return style.Render(fmt.Sprintf("%-11s", text))
}

func size(bytes uint64) string {
	if bytes >= 1<<30 {
		return fmt.Sprintf("%.1fG", float64(bytes)/(1<<30))
	}
	return fmt.Sprintf("%dM", bytes>>20)
}

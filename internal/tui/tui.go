// Package tui holds labctl's terminal interface.
package tui

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/cahyasetya/labctl/internal/catalog"
	"github.com/cahyasetya/labctl/internal/compose"
)

const refreshEvery = 2 * time.Second

// Client is what the interface needs from Docker.
type Client interface {
	Ping(context.Context) error
	Status(context.Context, catalog.Service) (compose.State, error)
	Up(context.Context, catalog.Service) error
	Down(context.Context, catalog.Service) error
}

// Model is the root Bubble Tea model.
type Model struct {
	client   Client
	services []catalog.Service
	cursor   int
	width    int

	checked   bool  // the first refresh has finished
	dockerErr error // why Docker is unavailable, if it is
	states    map[string]compose.State
	busy      map[string]string // service name to the action under way
	statusErr error
	actionErr error
}

type (
	tickMsg   struct{}
	statusMsg struct {
		dockerErr error
		states    map[string]compose.State
		err       error
	}
	actionMsg struct {
		service string
		result  compose.State // expected state if it worked
		err     error
	}
)

// New returns the initial model.
func New(client Client, services []catalog.Service) Model {
	return Model{
		client:   client,
		services: services,
		states:   map[string]compose.State{},
		busy:     map[string]string{},
	}
}

func (m Model) Init() tea.Cmd { return m.refresh }

// refresh asks Docker for the state of every service.
func (m Model) refresh() tea.Msg {
	ctx := context.Background()
	if err := m.client.Ping(ctx); err != nil {
		return statusMsg{dockerErr: err}
	}
	found := make([]compose.State, len(m.services))
	errs := make([]error, len(m.services))
	var wg sync.WaitGroup
	for i, s := range m.services {
		wg.Go(func() {
			if found[i], errs[i] = m.client.Status(ctx, s); errs[i] != nil {
				errs[i] = fmt.Errorf("%s: %w", s.Name, errs[i])
			}
		})
	}
	wg.Wait()

	msg := statusMsg{states: map[string]compose.State{}, err: errors.Join(errs...)}
	for i, s := range m.services {
		if errs[i] == nil {
			msg.states[s.Name] = found[i]
		}
	}
	return msg
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case tickMsg:
		return m, m.refresh
	case statusMsg:
		m.checked = true
		m.dockerErr, m.states, m.statusErr = msg.dockerErr, msg.states, msg.err
		return m, tea.Tick(refreshEvery, func(time.Time) tea.Msg { return tickMsg{} })
	case actionMsg:
		delete(m.busy, msg.service)
		if msg.err != nil {
			m.actionErr = fmt.Errorf("%s: %w", msg.service, msg.err)
		} else if m.states != nil {
			m.states[msg.service] = msg.result // until the next refresh
		}
	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "up", "k":
			m.cursor = max(m.cursor-1, 0)
		case "down", "j":
			m.cursor = max(min(m.cursor+1, len(m.services)-1), 0)
		case "s":
			return m.toggle()
		}
	}
	return m, nil
}

// toggle starts the selected service, or stops it if it is running.
func (m Model) toggle() (tea.Model, tea.Cmd) {
	if len(m.services) == 0 {
		return m, nil
	}
	s := m.services[m.cursor]
	state, known := m.states[s.Name]
	if !known || m.busy[s.Name] != "" {
		return m, nil
	}
	label, act, result := "stopping", m.client.Down, compose.Stopped
	if state == compose.Stopped || state == compose.Failed {
		label, act, result = "starting", m.client.Up, compose.Starting
	}
	m.busy[s.Name] = label
	m.actionErr = nil
	return m, func() tea.Msg {
		return actionMsg{s.Name, result, act(context.Background(), s)}
	}
}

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
	var b strings.Builder
	fmt.Fprintf(&b, "%s  docker: %s\n\n", bold.Render("labctl"), m.dockerStatus())
	b.WriteString(faint.Render(fmt.Sprintf("  %-14s %-11s %s", "SERVICE", "STATUS", "PORT")) + "\n")
	for i, s := range m.services {
		cursor := " "
		if i == m.cursor {
			cursor = ">"
		}
		fmt.Fprintf(&b, "%s %-14s %s %d\n", cursor, s.Name, m.status(s.Name), s.Port)
	}
	for _, err := range []error{m.actionErr, m.statusErr} {
		if err != nil {
			b.WriteString("\n" + red.Width(m.width).Render(err.Error()) + "\n")
		}
	}
	b.WriteString("\n" + faint.Render("[s]tart/stop  [↑/↓] select  [q]uit") + "\n")
	return b.String()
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

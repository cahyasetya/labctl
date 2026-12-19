// Package tui holds labctl's terminal interface.
package tui

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/cahyasetya/labctl/internal/catalog"
	"github.com/cahyasetya/labctl/internal/compose"
	"github.com/cahyasetya/labctl/internal/engine"
)

// Changes arrive as events; this catches anything they miss.
const refreshEvery = 5 * time.Second

// Docker sends new usage numbers about once a second.
const usageEvery = time.Second

// Client is what the interface needs from Docker.
type Client interface {
	Ping(context.Context) error
	Status(context.Context, catalog.Service) (compose.State, error)
	Up(context.Context, catalog.Service) error
	Down(context.Context, catalog.Service) error
	Reset(context.Context, catalog.Service) error
	Nodes(context.Context, catalog.Service) (int, error)
	SetNodes(context.Context, catalog.Service, int) error
	Shell(catalog.Service) *exec.Cmd
	Members(context.Context, catalog.Service) (nodes, helpers []compose.Node, err error)
	NodeShell(catalog.Service, compose.Node) *exec.Cmd
	Logs(ctx context.Context, s catalog.Service, container string) (<-chan string, error)
	Details(context.Context) (map[string]engine.Details, error)
	Changes() <-chan struct{}
}

// Model is the root Bubble Tea model.
type Model struct {
	client        Client
	services      []catalog.Service
	changes       <-chan struct{}
	copy          func(string) tea.Cmd
	cursor        int
	width, height int

	// Refreshes can overlap. Each has a number, and results older than
	// applied are dropped.
	seq, applied int

	checked    bool  // the first refresh has finished
	dockerErr  error // why Docker is unavailable, if it is
	states     map[string]compose.State
	details    map[string]engine.Details // by compose project
	busy       map[string]string         // service name to the action under way
	statusErr  error
	actionErr  error
	notice     string
	resetting  string         // service waiting for the user to confirm a reset
	sizing     string         // service waiting for the user to give its number of nodes
	nodes      map[string]int // nodes that each created cluster has
	logs       *logView
	list       *nodeList
	dash       *dashboard
	history    map[string][]sample // of recent usage
	help       bool
	configErr  error
	config     *Config
	restarting []string // changed services waiting for the user to confirm a restart
}

type (
	tickMsg        struct{}
	detailsTickMsg struct{}
	changedMsg     struct{}
	detailsMsg     map[string]engine.Details
	copiedMsg      struct {
		text string
		err  error
	}
	shellMsg struct {
		service string
		err     error
	}
	statusMsg struct {
		seq       int
		periodic  bool // schedules the next one
		dockerErr error
		states    map[string]compose.State
		nodes     map[string]int
		err       error
	}
	actionMsg struct {
		service string
		result  compose.State // expected state if it worked
		err     error
	}
)

// New returns the initial model. configErr is shown until the app closes.
func New(client Client, services []catalog.Service, configErr error) Model {
	return Model{
		client:    client,
		services:  slices.Clone(services), // the number of nodes can change
		changes:   client.Changes(),
		copy:      copyText,
		states:    map[string]compose.State{},
		busy:      map[string]string{},
		history:   map[string][]sample{},
		configErr: configErr,
	}
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(m.refresh(true), m.loadDetails, m.waitForChange)
}

func (m Model) waitForChange() tea.Msg {
	<-m.changes
	return changedMsg{}
}

func (m Model) loadDetails() tea.Msg {
	d, _ := m.client.Details(context.Background()) // the status refresh reports Docker problems
	return detailsMsg(d)
}

// refresh asks Docker for the state of every service.
func (m Model) refresh(periodic bool) tea.Cmd {
	client, services, msg := m.client, m.services, statusMsg{seq: m.seq, periodic: periodic}
	return func() tea.Msg {
		ctx := context.Background()
		if msg.dockerErr = client.Ping(ctx); msg.dockerErr != nil {
			return msg
		}
		found := make([]compose.State, len(services))
		nodes := make([]int, len(services))
		errs := make([]error, len(services))
		var wg sync.WaitGroup
		for i, s := range services {
			wg.Go(func() {
				found[i], errs[i] = client.Status(ctx, s)
				if s.MaxNodes > 0 && errs[i] == nil {
					nodes[i], errs[i] = client.Nodes(ctx, s)
				}
				if errs[i] != nil {
					errs[i] = fmt.Errorf("%s: %w", s.Name, errs[i])
				}
			})
		}
		wg.Wait()
		msg.err = errors.Join(errs...)
		msg.states, msg.nodes = map[string]compose.State{}, map[string]int{}
		for i, s := range services {
			if errs[i] == nil {
				msg.states[s.Name], msg.nodes[s.Name] = found[i], nodes[i]
			}
		}
		return msg
	}
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tickMsg:
		m.seq++
		return m, m.refresh(true)
	case detailsTickMsg:
		return m, m.loadDetails
	case changedMsg:
		m.seq++
		return m, tea.Batch(m.refresh(false), m.waitForChange)
	case detailsMsg:
		m.details = msg
		if msg != nil { // nil if Docker did not answer
			m.record(time.Now(), msg)
		}
		return m, tea.Tick(usageEvery, func(time.Time) tea.Msg { return detailsTickMsg{} })
	case statusMsg:
		if msg.seq >= m.applied {
			m.applied, m.checked = msg.seq, true
			m.dockerErr, m.states, m.nodes, m.statusErr = msg.dockerErr, msg.states, msg.nodes, msg.err
		}
		var next []tea.Cmd
		if m.list != nil {
			next = append(next, m.loadNodes)
		}
		if msg.periodic {
			next = append(next, tea.Tick(refreshEvery, func(time.Time) tea.Msg { return tickMsg{} }))
		}
		return m, tea.Batch(next...)
	case nodesMsg:
		if m.list != nil && m.list.service.Name == msg.service {
			m.list = m.list.with(msg)
		}
	case actionMsg:
		delete(m.busy, msg.service)
		if msg.err != nil {
			m.actionErr = fmt.Errorf("%s: %w", msg.service, msg.err)
		} else if m.states != nil {
			m.states[msg.service] = msg.result // until the refresh below
		}
		m.seq++
		m.applied = m.seq // anything asked before this is out of date
		return m, m.refresh(false)
	case copiedMsg:
		if msg.err != nil {
			m.actionErr = fmt.Errorf("copy: %w", msg.err)
		} else {
			m.notice = "Copied " + msg.text
		}
	case shellMsg:
		// Shells pass on the exit code of the last thing typed in them, so only
		// report codes that mean docker could not run the shell.
		var exit *exec.ExitError
		if errors.As(msg.err, &exit) && (exit.ExitCode() < 125 || exit.ExitCode() > 127) {
			return m, nil
		}
		if msg.err != nil {
			m.actionErr = fmt.Errorf("%s: open shell: %w", msg.service, msg.err)
		}
	case editedMsg:
		if msg.err != nil {
			m.actionErr = fmt.Errorf("editor: %w", msg.err)
			return m, nil
		}
		return m.reload()
	case logMsg:
		if m.logs == nil || m.logs.id != msg.id {
			return m, nil // from a view that is closed
		}
		return m, m.logs.receive(msg)
	case tea.KeyPressMsg:
		return m.key(msg.String())
	}
	return m, nil
}

// run starts an action on a service in the background.
func (m Model) run(s catalog.Service, label string, act func(context.Context, catalog.Service) error, result compose.State) (tea.Model, tea.Cmd) {
	if m.busy[s.Name] != "" {
		return m, nil
	}
	m.busy[s.Name] = label
	m.actionErr = nil
	return m, func() tea.Msg {
		return actionMsg{s.Name, result, act(context.Background(), s)}
	}
}

// port is the host port the service is on, or would be on once started.
func (m Model) port(s catalog.Service) int {
	if p := m.details[s.Project()].Ports[s.ContainerPort]; p != 0 && !s.PortPerNode {
		return p
	}
	return s.Port
}

// nodeCount is how many nodes a cluster has, or will have once started.
func (m Model) nodeCount(s catalog.Service) int {
	if n := m.nodes[s.Name]; n > 0 {
		return n
	}
	return s.Nodes
}

// copyText uses the system's clipboard command if there is one, because not
// every terminal (macOS Terminal, for one) lets programs set the clipboard.
func copyText(text string) tea.Cmd {
	for _, tool := range [][]string{{"pbcopy"}, {"wl-copy"}, {"xclip", "-selection", "clipboard"}} {
		if path, err := exec.LookPath(tool[0]); err == nil {
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, path, tool[1:]...)
				cmd.Stdin = strings.NewReader(text)
				return copiedMsg{text, cmd.Run()}
			}
		}
	}
	return tea.Sequence(tea.SetClipboard(text), func() tea.Msg { return copiedMsg{text: text} })
}

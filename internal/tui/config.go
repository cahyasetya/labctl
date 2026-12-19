package tui

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/cahyasetya/labctl/internal/catalog"
	"github.com/cahyasetya/labctl/internal/compose"
)

// Config is the user's config file.
type Config struct {
	Path   string
	Create func() error // makes an example if there is no file
	Load   func() ([]catalog.Service, error)
}

// editedMsg arrives when the user closes the editor.
type editedMsg struct{ err error }

// WithConfig lets the user edit the config file from labctl.
func (m Model) WithConfig(c Config) Model {
	m.config = &c
	return m
}

func (m Model) editConfig() (tea.Model, tea.Cmd) {
	if m.config == nil {
		m.notice = "There is no place for a config file, because your home folder is not known"
		return m, nil
	}
	m.actionErr = nil
	if err := m.config.Create(); err != nil {
		m.actionErr = fmt.Errorf("config: %w", err)
		return m, nil
	}
	return m, tea.ExecProcess(editor(m.config.Path), func(err error) tea.Msg { return editedMsg{err} })
}

// editor opens a file in the user's editor, which can have arguments of its own.
func editor(path string) *exec.Cmd {
	command := "vi"
	for _, name := range []string{"EDITOR", "VISUAL"} {
		if v := os.Getenv(name); v != "" {
			command = v
		}
	}
	return exec.Command("sh", "-c", command+` "$1"`, "sh", path)
}

// reload applies the config file, and asks whether to restart the services that
// it changes. If the file has a mistake, everything stays as it was.
func (m Model) reload() (tea.Model, tea.Cmd) {
	services, err := m.config.Load()
	m.configErr = err
	if err != nil {
		return m, nil
	}
	before := map[string]catalog.Service{}
	for _, s := range m.services {
		before[s.Name] = s
	}
	m.restarting = nil
	var fewer []error
	for _, s := range services {
		old, known := before[s.Name]
		old.Nodes = s.Nodes // only matters when a cluster is created
		if known && s.KeepsCores && max(s.CPUs, 1) < max(old.CPUs, 1) {
			fewer = append(fewer, fmt.Errorf("%s cannot start with fewer cores than before while it has data. Set cpus back to %d, or reset it", s.Name, old.CPUs))
			continue
		}
		if known && !reflect.DeepEqual(old, s) && running(m.states[s.Name]) && m.states[s.Name] != "" && m.busy[s.Name] == "" {
			m.restarting = append(m.restarting, s.Name)
		}
	}
	m.actionErr = errors.Join(fewer...)
	selected := ""
	if len(m.services) > 0 {
		selected = m.services[m.cursor].Name
	}
	m.services = services
	m.cursor = max(slices.IndexFunc(services, func(s catalog.Service) bool { return s.Name == selected }), 0)
	if len(m.restarting) == 0 {
		m.notice = "Loaded " + m.config.Path
	}
	m.seq++
	return m, m.refresh(false)
}

// restart starts the changed services again. Compose replaces the containers
// that have other settings now, and keeps their data.
func (m Model) restart(names []string) (tea.Model, tea.Cmd) {
	var all []tea.Cmd
	for _, s := range m.services {
		if slices.Contains(names, s.Name) {
			next, cmd := m.run(s, "restarting", m.client.Up, compose.Starting)
			m = next.(Model)
			all = append(all, cmd)
		}
	}
	return m, tea.Batch(all...)
}

// limits describes the resources that the user set for a service, if any.
func limits(s catalog.Service) string {
	var parts []string
	if s.Memory != "" {
		parts = append(parts, s.Memory+" of memory")
	}
	if s.CPUs == 1 {
		parts = append(parts, "1 core")
	} else if s.CPUs > 1 {
		parts = append(parts, fmt.Sprintf("%d cores", s.CPUs))
	}
	if len(parts) == 0 {
		return ""
	}
	text := "Set to use up to " + strings.Join(parts, " and ")
	if s.Nodes > 1 {
		text += " for each node"
	}
	return text
}

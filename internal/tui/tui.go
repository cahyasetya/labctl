// Package tui holds labctl's terminal interface.
package tui

import tea "charm.land/bubbletea/v2"

// Model is the root Bubble Tea model.
type Model struct{}

// New returns the initial model.
func New() Model { return Model{} }

func (m Model) Init() tea.Cmd { return nil }

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		}
	}
	return m, nil
}

func (m Model) View() tea.View {
	v := tea.NewView("labctl\n\nNo services yet.\n\n[q]uit\n")
	v.AltScreen = true
	return v
}

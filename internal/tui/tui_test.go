package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestQuitKey(t *testing.T) {
	_, cmd := New().Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if cmd == nil {
		t.Fatal("q should return a command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("q should quit")
	}
}

func TestOtherKeysDoNotQuit(t *testing.T) {
	if _, cmd := New().Update(tea.KeyPressMsg{Code: 'x', Text: "x"}); cmd != nil {
		t.Fatal("x should do nothing")
	}
}

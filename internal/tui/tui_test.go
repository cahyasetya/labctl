package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/cahyasetya/labctl/internal/catalog"
	"github.com/cahyasetya/labctl/internal/compose"
)

type fake struct {
	pingErr, upErr error
	state          compose.State
	statusErrFor   string // service whose status cannot be read
	ups, downs     int
}

func (f *fake) Ping(context.Context) error { return f.pingErr }
func (f *fake) Status(_ context.Context, s catalog.Service) (compose.State, error) {
	if s.Name == f.statusErrFor {
		return "", errors.New("no status")
	}
	return f.state, nil
}
func (f *fake) Up(context.Context, catalog.Service) error   { f.ups++; return f.upErr }
func (f *fake) Down(context.Context, catalog.Service) error { f.downs++; return nil }

// loaded returns a model that has finished its first refresh.
func loaded(f *fake) Model {
	m := New(f, []catalog.Service{{Name: "one", Port: 1}, {Name: "two", Port: 2}})
	m, _ = send(m, m.Init()())
	return m
}

func send(m Model, msg tea.Msg) (Model, tea.Cmd) {
	next, cmd := m.Update(msg)
	return next.(Model), cmd
}

func press(m Model, key rune) (Model, tea.Cmd) {
	return send(m, tea.KeyPressMsg{Code: key, Text: string(key)})
}

func wantScreen(t *testing.T, m Model, want string) {
	t.Helper()
	if got := m.render(); !strings.Contains(got, want) {
		t.Fatalf("missing %q in:\n%s", want, got)
	}
}

func TestQuitKey(t *testing.T) {
	_, cmd := press(loaded(&fake{}), 'q')
	if cmd == nil {
		t.Fatal("q should return a command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("q should quit")
	}
}

func TestCursorStaysInTheList(t *testing.T) {
	m := loaded(&fake{state: compose.Stopped})
	m, _ = press(m, 'k')
	wantScreen(t, m, "> one")
	for range 3 {
		m, _ = press(m, 'j')
	}
	wantScreen(t, m, "> two")
}

func TestStartIgnoresRepeatPresses(t *testing.T) {
	f := &fake{state: compose.Stopped}
	m, cmd := press(loaded(f), 's')
	wantScreen(t, m, "starting")
	if f.ups != 0 {
		t.Fatal("Update must not call Docker itself")
	}
	if _, again := press(m, 's'); again != nil {
		t.Fatal("a second press should do nothing")
	}
	m, _ = send(m, cmd())
	if f.ups != 1 || f.downs != 0 {
		t.Fatalf("ups %d, downs %d", f.ups, f.downs)
	}
	wantScreen(t, m, "starting")
}

func TestStopsARunningService(t *testing.T) {
	for _, state := range []compose.State{compose.Ready, compose.Starting, compose.Unhealthy} {
		f := &fake{state: state}
		m, cmd := press(loaded(f), 's')
		wantScreen(t, m, "stopping")
		cmd()
		if f.downs != 1 || f.ups != 0 {
			t.Fatalf("%s: ups %d, downs %d", state, f.ups, f.downs)
		}
	}
}

func TestFailedStartIsShownAndCanBeRetried(t *testing.T) {
	f := &fake{state: compose.Stopped, upErr: errors.New("port is already allocated")}
	m, cmd := press(loaded(f), 's')
	m, _ = send(m, cmd())
	wantScreen(t, m, "one: port is already allocated")
	wantScreen(t, m, "stopped")
	m, cmd = press(m, 's')
	if cmd == nil {
		t.Fatal("should be able to retry")
	}
	if strings.Contains(m.render(), "allocated") {
		t.Fatal("retrying should clear the old error")
	}
}

func TestOneBadStatusDoesNotHideTheOthers(t *testing.T) {
	m := loaded(&fake{state: compose.Ready, statusErrFor: "one"})
	wantScreen(t, m, "one: no status")
	wantScreen(t, m, "ready")
}

func TestDockerGoesAwayAndComesBack(t *testing.T) {
	f := &fake{state: compose.Ready}
	m := loaded(f)
	wantScreen(t, m, "ready")

	f.pingErr = errors.New("cannot connect")
	m, next := send(m, m.refresh())
	wantScreen(t, m, "not running")
	if strings.Contains(m.render(), "ready") {
		t.Fatal("old states should not be shown")
	}
	if _, cmd := press(m, 's'); cmd != nil {
		t.Fatal("s should do nothing without Docker")
	}
	if next == nil {
		t.Fatal("should keep checking")
	}

	f.pingErr = nil
	m, _ = send(m, m.refresh())
	wantScreen(t, m, "ready")
}

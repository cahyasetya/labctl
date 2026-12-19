package tui

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/cahyasetya/labctl/internal/catalog"
	"github.com/cahyasetya/labctl/internal/compose"
)

func TestEditedConfig(t *testing.T) {
	f := &fake{state: compose.Ready}
	m := loaded(f)
	m, _ = press(m, 'j')
	changed := append([]catalog.Service{{Name: "new"}}, m.services...)
	changed[2].Memory, changed[2].CPUs = "2G", 2
	var loadErr error
	m = m.WithConfig(Config{Path: "/x/config.yaml", Create: func() error { return nil },
		Load: func() ([]catalog.Service, error) { return changed, loadErr }})

	loadErr = errors.New("a mistake")
	m, _ = send(m, editedMsg{})
	wantScreen(t, m, "a mistake")
	if len(m.services) != 2 {
		t.Fatal("a file with a mistake should change nothing")
	}
	loadErr = nil
	m, _ = send(m, editedMsg{})
	for _, want := range []string{"Restart two to use", "> two", "up to 2G of memory and 2 cores"} {
		wantScreen(t, m, want)
	}
	later, _ := press(m, 'n')
	wantScreen(t, later, "at the next start")
	if f.ups != 0 {
		t.Fatal("should not restart")
	}
	m, cmd := press(m, 'y')
	wantScreen(t, m, "restarting")
	if cmd(); f.ups != 1 {
		t.Fatalf("restarted %d services", f.ups)
	}
	m, _ = send(m, actionMsg{service: "two", result: compose.Starting})
	m, _ = send(m, editedMsg{}) // closed without a change
	wantScreen(t, m, "Loaded /x/config.yaml")
}

func TestFewerCoresIsRefused(t *testing.T) {
	f := &fake{state: compose.Ready}
	m := loaded(f)
	m.services[0].KeepsCores, m.services[0].CPUs = true, 2
	less := []catalog.Service{m.services[0], m.services[1]}
	less[0].CPUs = 0
	m = m.WithConfig(Config{Load: func() ([]catalog.Service, error) { return less, nil }})
	m, _ = send(m, editedMsg{})
	wantScreen(t, m, "one cannot start with fewer cores")
	if len(m.restarting) > 0 {
		t.Fatal("should not offer a restart that fails")
	}
}

func TestEditorWithArguments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "with space.yaml")
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "touch -a")
	if err := editor(path).Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

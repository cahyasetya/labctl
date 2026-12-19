package main

import (
	"fmt"
	"os"

	tea "charm.land/bubbletea/v2"

	"github.com/cahyasetya/labctl/internal/backend"
	"github.com/cahyasetya/labctl/internal/catalog"
	"github.com/cahyasetya/labctl/internal/tui"
)

func main() {
	if _, err := tea.NewProgram(tui.New(backend.New(), catalog.All())).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "labctl:", err)
		os.Exit(1)
	}
}

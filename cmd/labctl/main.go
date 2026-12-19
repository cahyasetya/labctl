package main

import (
	"flag"
	"fmt"
	"os"
	"runtime/debug"

	tea "charm.land/bubbletea/v2"

	"github.com/cahyasetya/labctl/internal/backend"
	"github.com/cahyasetya/labctl/internal/catalog"
	"github.com/cahyasetya/labctl/internal/config"
	"github.com/cahyasetya/labctl/internal/tui"
)

// version is set when building a release.
var version string

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "labctl: unexpected argument %q\n", flag.Arg(0))
		flag.Usage()
		os.Exit(2)
	}
	if *showVersion {
		if info, ok := debug.ReadBuildInfo(); ok && version == "" {
			version = info.Main.Version
		}
		fmt.Println("labctl", version)
		return
	}

	services := catalog.All()
	path, err := config.Path()
	if err == nil {
		services, err = config.Load(path, services)
	}
	model := tui.New(backend.New(), services, err)
	if path != "" {
		model = model.WithConfig(tui.Config{
			Path:   path,
			Create: func() error { return config.Create(path) },
			Load:   func() ([]catalog.Service, error) { return config.Load(path, catalog.All()) },
		})
	}
	if _, err := tea.NewProgram(model).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "labctl:", err)
		os.Exit(1)
	}
}

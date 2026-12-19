// Package config reads the user's config file and applies it to the catalog.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/cahyasetya/labctl/internal/catalog"
)

// entry is one service in the config file.
type entry struct {
	Port  int    `yaml:"port"`
	Image string `yaml:"image"` // built-in services only
	Nodes *int   `yaml:"nodes"` // built-in clusters only

	// For each node; built-in services only.
	Memory string   `yaml:"memory"`
	CPUs   *float64 `yaml:"cpus"` // whole; an int would drop the rest silently

	// The user's own services only.
	File  string `yaml:"file"`
	URL   string `yaml:"url"`
	Shell *struct {
		Service string   `yaml:"service"`
		Command []string `yaml:"command"`
	} `yaml:"shell"`
}

// Path is where the config file is read from.
func Path() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "labctl", "config.yaml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "labctl", "config.yaml"), nil
}

// example is what a new config file starts with.
const example = `# Settings for labctl. Press E in labctl to edit this file: when you close it,
# labctl offers to restart the running services that you changed. Data is kept.
#
# Remove the # in front of a line to use it. memory and cpus are for each node.
services:
  # postgres: {memory: 512M, cpus: 1, port: 5440}
  # scylla: {memory: 2G, cpus: 2}
  # scylla-cluster: {memory: 1G, nodes: 3}
  # redpanda: {memory: 1G}
`

// Create writes an example config file if there is none yet.
func Create(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(example)
	return errors.Join(err, f.Close())
}

// Load returns the built-in services with the config file at path applied. The
// services are usable even when there is an error: entries that are wrong are
// left out, or keep their defaults if built in. A missing file is fine.
func Load(path string, builtin []catalog.Service) ([]catalog.Service, error) {
	services := append([]catalog.Service(nil), builtin...)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return services, nil
	}
	if err != nil {
		return services, fmt.Errorf("config: %w", err)
	}
	var file struct {
		Services yaml.Node `yaml:"services"`
	}
	if err := strict(data, &file); err != nil {
		return services, fmt.Errorf("config %s: %w", path, err)
	}
	if file.Services.Kind != 0 && file.Services.Tag != "!!null" && file.Services.Kind != yaml.MappingNode {
		return services, fmt.Errorf("config %s: services should be a list of names, each with its settings", path)
	}

	var errs []error
	seen := map[string]bool{}
	// Walk the nodes instead of a map, to keep the order of the file.
	for i := 0; i+1 < len(file.Services.Content); i += 2 {
		name := file.Services.Content[i].Value
		if seen[name] {
			errs = append(errs, fmt.Errorf("config: %s: listed twice", name))
			continue
		}
		seen[name] = true
		if services, err = apply(services, len(builtin), name, file.Services.Content[i+1], filepath.Dir(path)); err != nil {
			errs = append(errs, fmt.Errorf("config: %s: %w", name, err))
		}
	}
	return services, errors.Join(errs...)
}

func apply(services []catalog.Service, builtins int, name string, node *yaml.Node, dir string) ([]catalog.Service, error) {
	data, err := yaml.Marshal(node)
	if err != nil {
		return services, err
	}
	var e entry
	if err := strict(data, &e); err != nil {
		return services, err
	}
	if e.Port < 0 || e.Port > 65535 {
		return services, fmt.Errorf("port %d is not between 1 and 65535", e.Port)
	}
	for i := range services[:builtins] {
		s := &services[i]
		if s.Name != name {
			continue
		}
		if e.File != "" || e.URL != "" || e.Shell != nil {
			return services, errors.New("this is a built-in service, so only port, image, memory, cpus and nodes can be set; use another name for your own")
		}
		if e.Nodes != nil {
			if s.MaxNodes == 0 {
				return services, errors.New("its number of nodes cannot change")
			}
			if *e.Nodes < 1 || *e.Nodes > s.MaxNodes {
				return services, fmt.Errorf("nodes should be between 1 and %d", s.MaxNodes)
			}
			s.Nodes = *e.Nodes
		}
		if n := s.PortCount(); e.Port+n-1 > 65535 {
			return services, fmt.Errorf("port should be at most %d, because the service also uses the ports after it", 65536-n)
		}
		if e.Port != 0 {
			s.Port = e.Port
		}
		if e.Memory != "" && !validMemory.MatchString(e.Memory) {
			return services, fmt.Errorf("memory %q should be a whole number with M or G, such as 512M or 2G", e.Memory)
		}
		if e.CPUs != nil {
			if *e.CPUs < 1 || *e.CPUs != math.Trunc(*e.CPUs) {
				return services, errors.New("cpus should be a whole number of cores, at least 1")
			}
			s.CPUs = int(*e.CPUs)
		}
		s.Memory = e.Memory
		s.Image = e.Image
		return services, nil
	}

	s, err := own(name, e, dir)
	if err != nil {
		return services, err
	}
	return append(services, s), nil
}

var validMemory = regexp.MustCompile(`^[1-9][0-9]*[MG]$`)

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// own turns an entry into a service that runs the user's compose file.
func own(name string, e entry, dir string) (catalog.Service, error) {
	s := catalog.Service{Name: name, Port: e.Port, URL: e.URL}
	if !validName.MatchString(name) {
		return s, errors.New("names can only use lowercase letters, digits, - and _")
	}
	if e.File == "" {
		return s, errors.New("file is missing; set it to the path of a compose file")
	}
	if e.Image != "" {
		return s, errors.New("image only works for built-in services; change it in the compose file")
	}
	if e.Memory != "" || e.CPUs != nil {
		return s, errors.New("memory and cpus only work for built-in services; set limits in the compose file")
	}
	if e.Nodes != nil {
		return s, errors.New("nodes only works for built-in clusters")
	}
	path := e.File
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return s, err
		}
		path = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return s, err
	}
	if info.IsDir() {
		return s, fmt.Errorf("%s is a folder; give the compose file in it", path)
	}
	s.File = path
	if s.URL == "" && s.Port != 0 {
		s.URL = "localhost:{port}"
	}
	if strings.Contains(s.URL, "{port}") && s.Port == 0 {
		return s, errors.New("url uses {port}, but port is not set")
	}
	if e.Shell != nil {
		if e.Shell.Service == "" {
			return s, errors.New("shell needs a service, the name of one in the compose file")
		}
		s.ShellService, s.Shell = e.Shell.Service, e.Shell.Command
		if len(s.Shell) == 0 {
			s.Shell = []string{"sh"}
		}
	}
	return s, nil
}

// strict decodes YAML and rejects unknown keys, so typos are noticed.
func strict(data []byte, into any) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	err := dec.Decode(into)
	if err != nil && err.Error() == "EOF" { // only comments
		return nil
	}
	var typeErr *yaml.TypeError
	if errors.As(err, &typeErr) {
		return errors.New(strings.Join(typeErr.Errors, "; "))
	}
	return err
}

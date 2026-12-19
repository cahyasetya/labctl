package config

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cahyasetya/labctl/internal/catalog"
)

// load writes a config next to a compose file called app.yml and loads it.
func load(t *testing.T, text string) (string, []catalog.Service, error) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{"config.yaml": text, "app.yml": "services: {}"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	services, err := Load(filepath.Join(dir, "config.yaml"), catalog.All())
	return dir, services, err
}

func TestNothingConfigured(t *testing.T) {
	missing, err := Load(filepath.Join(t.TempDir(), "config.yaml"), catalog.All())
	if err != nil || !reflect.DeepEqual(missing, catalog.All()) {
		t.Fatalf("missing file: %v", err)
	}
	for _, text := range []string{"", "# nothing yet\n", "services:\n", "services: {}\n"} {
		if _, got, err := load(t, text); err != nil || !reflect.DeepEqual(got, catalog.All()) {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func TestOverridesAndOwnServices(t *testing.T) {
	dir, got, err := load(t, `
services:
  zeta:
    file: app.yml
    port: 9200
    url: http://localhost:{port}/x
    shell: {service: es01, command: [bash, -l]}
  postgres:
    port: 5433
    image: postgres:16-alpine
  alpha:
    file: ./app.yml
    port: 81
    shell: {service: web}
`)
	if err != nil {
		t.Fatal(err)
	}
	if p := got[0]; p.Port != 5433 || p.ContainerPort != 5432 || p.Image != "postgres:16-alpine" ||
		p.Address(p.Port) != "postgres://dev:dev@localhost:5433/dev" {
		t.Errorf("postgres: %+v", p)
	}
	if catalog.All()[0].Port != 5432 {
		t.Error("the defaults were changed")
	}
	file := filepath.Join(dir, "app.yml")
	want := []catalog.Service{
		{Name: "zeta", Port: 9200, URL: "http://localhost:{port}/x", File: file, ShellService: "es01", Shell: []string{"bash", "-l"}},
		{Name: "alpha", Port: 81, URL: "localhost:{port}", File: file, ShellService: "web", Shell: []string{"sh"}},
	}
	if own := got[len(catalog.All()):]; !reflect.DeepEqual(own, want) {
		t.Errorf("got %+v\nwant %+v", own, want)
	}
}

func TestBadEntriesDoNotHideTheRest(t *testing.T) {
	for entry, want := range map[string]string{
		"bad: {port: 1}":                        "bad: file is missing",
		"bad: {file: nope.yml}":                 "no such file",
		"bad: {file: .}":                        "is a folder",
		"bad: {file: app.yml, prot: 1}":         "prot",
		"bad: {file: app.yml, port: 70000}":     "not between",
		"bad: {file: app.yml, port: abc}":       "abc",
		"bad: {file: app.yml, image: x}":        "only works for built-in",
		"bad: {file: app.yml, url: 'x:{port}'}": "port is not set",
		"bad: {file: app.yml, shell: {}}":       "shell needs a service",
		"Bad Name: {file: app.yml}":             "lowercase",
		"redis: {file: app.yml}":                "built-in",
		"bad: just text":                        "bad: ",
		"good: {file: app.yml}":                 "good: listed twice",
	} {
		_, got, err := load(t, "services:\n  good: {file: app.yml}\n  "+entry+"\n")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", entry, err, want)
		}
		if len(got) != len(catalog.All())+1 || got[len(got)-1].Name != "good" {
			t.Errorf("%s: should keep the good services, got %d", entry, len(got))
		}
	}
}

func TestNodes(t *testing.T) {
	_, got, err := load(t, "services: {scylla-cluster: {nodes: 5}}")
	i := slices.IndexFunc(got, func(s catalog.Service) bool { return s.Name == "scylla-cluster" })
	if err != nil || i < 0 || got[i].Nodes != 5 {
		t.Fatalf("got %+v, %v", got, err)
	}
	for entry, want := range map[string]string{
		"scylla-cluster: {nodes: 0}":      "between 1 and 5",
		"scylla-cluster: {nodes: 6}":      "between 1 and 5",
		"redpanda: {port: 65533}":         "at most 65531",
		"redis-cluster: {port: 65531}":    "at most 65530",
		"redis-sentinel: {port: 65531}":   "at most 65530",
		"redis-cluster: {nodes: 3}":       "cannot change",
		"redis: {nodes: 2}":               "cannot change",
		"mine: {file: app.yml, nodes: 2}": "only works for built-in clusters",
	} {
		if _, _, err := load(t, "services: {"+entry+"}"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", entry, err)
		}
	}
}

func TestResources(t *testing.T) {
	_, got, err := load(t, "services: {postgres: {memory: 512M, cpus: 2}}")
	if err != nil || got[0].Memory != "512M" || got[0].CPUs != 2 || got[1].Memory != "" {
		t.Fatalf("got %+v, %v", got[0], err)
	}
	for entry, want := range map[string]string{
		"redis: {memory: 512}":                "with M or G",
		"redis: {memory: 1.5G}":               "with M or G",
		"redis: {memory: 0G}":                 "with M or G",
		"redis: {cpus: 0}":                    "at least 1",
		"redis: {cpus: 1.5}":                  "whole number",
		"mine: {file: app.yml, memory: 512M}": "in the compose file",
		"mine: {file: app.yml, cpus: 1}":      "in the compose file",
	} {
		if _, _, err := load(t, "services: {"+entry+"}"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", entry, err)
		}
	}
}

func TestCreate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "labctl", "config.yaml")
	if err := Create(path); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(path, catalog.All()); err != nil || !reflect.DeepEqual(got, catalog.All()) {
		t.Fatalf("the example should change nothing: %v", err)
	}
	// Every line in it works once it is used.
	text, _ := os.ReadFile(path)
	used := strings.ReplaceAll(string(text), "  # ", "  ")
	if err := os.WriteFile(path, []byte(used), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(path, catalog.All()); err != nil || got[0].Memory != "512M" {
		t.Fatalf("example: %v", err)
	}
	if err := Create(path); err != nil {
		t.Fatal(err)
	}
	if text, _ := os.ReadFile(path); string(text) != used {
		t.Fatal("replaced a file that was there")
	}
}

func TestBrokenFileKeepsTheBuiltIns(t *testing.T) {
	for _, text := range []string{"services: [", "services: [a, b]", "servces: {}"} {
		if _, got, err := load(t, text); err == nil || len(got) != len(catalog.All()) {
			t.Errorf("%q: %d services, %v", text, len(got), err)
		}
	}
}

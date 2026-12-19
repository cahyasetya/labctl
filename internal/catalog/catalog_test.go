package catalog

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

func TestEntriesAreComplete(t *testing.T) {
	pinned := regexp.MustCompile(`(?m)^\s+image: \$\{LABCTL_IMAGE:-\S+:v?\d+\.\d+\S*\}$`)
	for _, s := range All() {
		t.Run(s.Name, func(t *testing.T) {
			file := string(s.Compose)
			if !strings.Contains(file, "\nname: "+s.Project()+"\n") {
				t.Errorf("compose name should be %s", s.Project())
			}
			service := strings.TrimSuffix(strings.TrimPrefix(s.Container(), s.Project()+"-"), "-1")
			if !strings.Contains(file, "\n  "+service+":\n") {
				t.Errorf("should define a service called %s", service)
			}
			if !strings.HasSuffix(strings.TrimSuffix(s.Address(1234), "/dev"), ":1234") || len(s.Shell) == 0 {
				t.Errorf("URL or shell missing: %q %q", s.Address(1234), s.Shell)
			}
			if !pinned.MatchString(file) {
				t.Error("image should be pinned to a version")
			}
			if !strings.Contains(file, "healthcheck:") {
				t.Error("healthcheck missing")
			}
			if want := fmt.Sprintf(`"127.0.0.1:${LABCTL_PORT:-%d}:%d"`, s.Port, s.ContainerPort); !strings.Contains(file, want) {
				t.Errorf("should publish %s", want)
			}
		})
	}
}

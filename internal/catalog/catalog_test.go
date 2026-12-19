package catalog

import (
	"fmt"
	"regexp"
	"strconv"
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
			for _, setting := range []string{"${LABCTL_MEMORY:-", "${LABCTL_CPUS:-"} {
				if !strings.Contains(file, setting) {
					t.Errorf("should use %s", setting)
				}
			}
			if len(s.Tools) == 0 {
				t.Error("management tools missing")
			}
			inside := strconv.Itoa(s.ContainerPort)
			if s.ContainerPort == 0 { // the same as on the host, also when the user changes it
				inside = fmt.Sprintf("${LABCTL_PORT:-%d}", s.Port)
			}
			if want := fmt.Sprintf(`"127.0.0.1:${LABCTL_PORT:-%d}:%s"`, s.Port, inside); !strings.Contains(file, want) {
				t.Errorf("should publish %s", want)
			}
		})
	}
}

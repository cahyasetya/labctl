package tui

import (
	"strings"
	"testing"

	"github.com/cahyasetya/labctl/internal/catalog"
	"github.com/cahyasetya/labctl/internal/compose"
)

// These have a fixed size: every address is shown, with no offer to resize.
func TestRedisNodesAreListed(t *testing.T) {
	for name, want := range map[string][2]string{
		"redis-cluster":  {"127.0.0.1:7001-7006", "127.0.0.1:7001,127.0.0.1:7002,127.0.0.1:7003,127.0.0.1:7004,127.0.0.1:7005,127.0.0.1:7006"},
		"redis-sentinel": {"127.0.0.1:26379-26381", "127.0.0.1:26379,127.0.0.1:26380,127.0.0.1:26381"},
	} {
		for _, s := range catalog.All() {
			if s.Name != name {
				continue
			}
			m := New(&fake{state: compose.Ready}, []catalog.Service{s}, nil)
			m, _ = send(m, m.refresh(true)())
			wantScreen(t, m, want[0])
			wantScreen(t, m, want[1])
			if strings.Contains(m.render(), "press n") {
				t.Errorf("%s cannot be resized", name)
			}
			if m, _ = press(m, 'n'); m.sizing != "" {
				t.Errorf("%s asks for a size", name)
			}
		}
	}
}

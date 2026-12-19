package compose

import (
	"cmp"
	"context"
	"os/exec"
	"slices"
	"strings"
	"sync"

	"github.com/cahyasetya/labctl/internal/catalog"
)

// Node is one container of a service.
type Node struct {
	Name      string // its compose service, such as node1
	Container string
	State     State
	Role      string // such as primary; empty if the nodes are equal or do not answer
}

// Members returns the containers of a service: its nodes, and the helpers that
// a cluster needs, such as a proxy.
func (c *Client) Members(ctx context.Context, s catalog.Service) (nodes, helpers []Node, err error) {
	all, err := c.ps(ctx, s)
	if err != nil {
		return nil, nil, err
	}
	for _, found := range all {
		n := Node{Name: found.Service, Container: found.Name, State: found.state()}
		if s.IsNode(n.Name) {
			nodes = append(nodes, n)
		} else {
			helpers = append(helpers, n)
		}
	}
	for _, list := range [][]Node{nodes, helpers} {
		slices.SortFunc(list, func(a, b Node) int { return cmp.Compare(a.Container, b.Container) })
	}
	if s.Role == "" {
		return nodes, helpers, nil
	}
	ctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	var wg sync.WaitGroup
	for i := range nodes {
		if n := &nodes[i]; n.State != Stopped && n.State != Failed {
			wg.Go(func() {
				// A node that cannot tell, for example while it starts, has no role.
				out, _ := c.docker(ctx, inContainer(s, "-i", n.Container, "sh", "-c", s.Role)...)
				n.Role = strings.TrimSpace(string(out))
			})
		}
	}
	wg.Wait()
	return nodes, helpers, nil
}

// NodeShell returns the command that opens a shell on a node. It starts by
// showing the service's example commands, if it has any.
func (c *Client) NodeShell(s catalog.Service, n Node) *exec.Cmd {
	const script = `if [ $# -gt 0 ]; then printf 'Manage it from here, for example with:\n'; printf '  %s\n' "$@"; fi
if command -v bash >/dev/null; then exec bash; fi; exec sh`
	args := append([]string{"sh", "-c", script, "sh"}, s.ToolsOn(n.Name)...)
	return exec.Command(c.bin, inContainer(s, "-it", n.Container, args...)...)
}

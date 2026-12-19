// Package backend combines docker compose and the Docker Engine API into what
// the interface needs.
package backend

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"github.com/cahyasetya/labctl/internal/catalog"
	"github.com/cahyasetya/labctl/internal/compose"
	"github.com/cahyasetya/labctl/internal/engine"
)

// Backend runs services with compose and reads live data from the engine.
type Backend struct {
	*compose.Client
	engine    *engine.Engine
	metricsMu sync.Mutex // one update of Grafana at a time
}

// New returns a backend. Docker does not have to be running yet.
func New() *Backend { return &Backend{Client: compose.New(), engine: &engine.Engine{}} }

// Details returns live information by compose project.
func (b *Backend) Details(ctx context.Context) (map[string]engine.Details, error) {
	return b.engine.Details(ctx)
}

// Changes signals that a service may have changed state.
func (b *Backend) Changes() <-chan struct{} { return b.engine.Changes() }

// Logs follows the logs of one of a service's containers, or of all of them if
// container is empty, until ctx is cancelled.
func (b *Backend) Logs(ctx context.Context, s catalog.Service, container string) (<-chan string, error) {
	return b.engine.Logs(ctx, s.Project(), container)
}

// Up starts a service, unless something else is using one of its ports.
func (b *Backend) Up(ctx context.Context, s catalog.Service) error {
	ports, err := b.Ports(ctx, s)
	if err != nil {
		return err
	}
	if err := b.checkPorts(ctx, s, ports); err != nil {
		return err
	}
	if err := b.Client.Up(ctx, s); err != nil {
		return err
	}
	return b.updateMetrics(ctx)
}

// Down stops a service and keeps its data.
func (b *Backend) Down(ctx context.Context, s catalog.Service) error {
	return b.remove(ctx, s, b.Client.Down)
}

// Reset removes a service and its data.
func (b *Backend) Reset(ctx context.Context, s catalog.Service) error {
	return b.remove(ctx, s, b.Client.Reset)
}

func (b *Backend) remove(ctx context.Context, s catalog.Service, act func(context.Context, catalog.Service) error) error {
	if err := b.leaveNetwork(ctx, s); err != nil {
		return err
	}
	return errors.Join(act(ctx, s), b.updateMetrics(ctx))
}

// SetNodes resizes a cluster, unless something else is using a port that a new
// node needs.
func (b *Backend) SetNodes(ctx context.Context, s catalog.Service, nodes int) error {
	if s.PortPerNode {
		have, err := b.Nodes(ctx, s)
		if err != nil {
			return err
		}
		var ports []int
		for i := have; i < nodes; i++ {
			ports = append(ports, s.Port+i)
		}
		if err := b.checkPorts(ctx, s, ports); err != nil {
			return err
		}
	}
	return errors.Join(b.Client.SetNodes(ctx, s, nodes), b.updateMetrics(ctx))
}

func (b *Backend) checkPorts(ctx context.Context, s catalog.Service, ports []int) error {
	for _, port := range ports {
		if !portInUse(port) {
			continue
		}
		name, project := b.engine.PortHolder(ctx, port)
		if name != "" && project == s.Project() {
			continue
		}
		holder := "another process"
		if name != "" {
			holder = "container " + name
		} else if p := processOn(ctx, port); p != "" {
			holder = p
		}
		return fmt.Errorf("port %d is already in use by %s", port, holder)
	}
	return nil
}

func portInUse(port int) bool {
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	// macOS lets us listen on 127.0.0.1 while another program listens on all
	// addresses, so try to connect first.
	if conn, err := net.DialTimeout("tcp", addr, 500*time.Millisecond); err == nil {
		conn.Close()
		return true
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return true
	}
	l.Close()
	return false
}

// processOn describes the process listening on a port, or returns "" if it
// cannot be seen, for example because it belongs to another user.
func processOn(ctx context.Context, port int) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lsof", "-nP", "-iTCP:"+strconv.Itoa(port), "-sTCP:LISTEN", "-Fpc").Output()
	if err != nil {
		return ""
	}
	var pid, command string
	for lines := bufio.NewScanner(bytes.NewReader(out)); lines.Scan() && command == ""; {
		if line := lines.Text(); line != "" {
			switch line[0] {
			case 'p':
				pid = line[1:]
			case 'c':
				command = line[1:]
			}
		}
	}
	if command == "" {
		return ""
	}
	return fmt.Sprintf("%s (pid %s)", command, pid)
}

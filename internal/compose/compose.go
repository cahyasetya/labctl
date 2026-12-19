// Package compose runs services through the docker compose CLI.
package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cahyasetya/labctl/internal/catalog"
)

const (
	pingTimeout   = 5 * time.Second
	statusTimeout = 10 * time.Second
	downTimeout   = time.Minute
	upTimeout     = 15 * time.Minute // may have to download the image
)

// Client runs the docker CLI.
type Client struct{ bin string }

// New returns a client that uses the docker command on the PATH.
func New() *Client { return &Client{bin: "docker"} }

// Ping reports whether the Docker daemon answers.
func (c *Client) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	_, err := c.docker(ctx, "version", "--format", "{{.Server.Version}}")
	return err
}

// Status returns the current state of a service.
func (c *Client) Status(ctx context.Context, s catalog.Service) (State, error) {
	all, err := c.ps(ctx, s)
	if err != nil {
		return "", err
	}
	return stateOf(all), nil
}

// ps lists a service's containers, running or not.
func (c *Client) ps(ctx context.Context, s catalog.Service) ([]container, error) {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	out, err := c.compose(ctx, s, "ps", "--all", "--format", "json")
	// compose lists the containers and then looks at each one, so it fails if
	// one is removed in between, as happens while a service stops.
	for try := 0; try < 5 && err != nil && strings.Contains(err.Error(), "No such container"); try++ {
		out, err = c.compose(ctx, s, "ps", "--all", "--format", "json")
	}
	if err != nil {
		return nil, err
	}
	return parsePS(out)
}

// Up starts a service. It returns once the containers run, which is before the
// service is ready.
func (c *Client) Up(ctx context.Context, s catalog.Service) error {
	ctx, cancel := context.WithTimeout(ctx, upTimeout)
	defer cancel()
	nodes, err := c.nodesToStart(ctx, s)
	if err != nil {
		return err
	}
	return c.up(ctx, s, nodes)
}

// nodesToStart is how many nodes a cluster starts with. One that has data needs
// all of its nodes back. It is 0 for services that are not clusters.
func (c *Client) nodesToStart(ctx context.Context, s catalog.Service) (int, error) {
	if s.MaxNodes == 0 {
		return 0, nil
	}
	have, err := c.Nodes(ctx, s)
	if err != nil || have > 0 {
		return have, err
	}
	return s.Nodes, nil
}

func (c *Client) up(ctx context.Context, s catalog.Service, nodes int) error {
	args := []string{"up", "--detach"}
	if s.MaxNodes > 0 {
		for i := 1; i <= nodes; i++ {
			args = append(args, fmt.Sprintf("node%d", i))
		}
	}
	_, err := c.compose(ctx, s, args...)
	return err
}

// Nodes returns how many nodes a cluster has, running or not, going by its
// volumes. It is 0 if the cluster has not been created.
func (c *Client) Nodes(ctx context.Context, s catalog.Service) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	out, err := c.docker(ctx, "volume", "ls", "--quiet", "--filter", "label=com.docker.compose.project="+s.Project())
	if err != nil {
		return 0, err
	}
	most := 0
	for _, name := range strings.Fields(string(out)) {
		if n, err := strconv.Atoi(strings.TrimPrefix(name, s.Project()+"_data")); err == nil {
			most = max(most, n)
		}
	}
	return most, nil
}

// SetNodes changes the number of nodes of a running cluster. New nodes are
// still starting when it returns. Nodes that go hand their data to the others
// first; if they cannot, they stay and an error is returned.
func (c *Client) SetNodes(ctx context.Context, s catalog.Service, nodes int) error {
	ctx, cancel := context.WithTimeout(ctx, upTimeout)
	defer cancel()
	if nodes < 1 || nodes > s.MaxNodes {
		return fmt.Errorf("the number of nodes should be between 1 and %d", s.MaxNodes)
	}
	have, err := c.Nodes(ctx, s)
	if err != nil {
		return err
	}
	if nodes > have {
		return c.up(ctx, s, nodes)
	}
	if s.Redpanda && nodes < have {
		if err := c.checkCopies(ctx, s, nodes); err != nil {
			return err
		}
	}
	for i := have; i > nodes; i-- {
		if err := c.removeNode(ctx, s, i); err != nil {
			return fmt.Errorf("remove node%d: %w", i, err)
		}
	}
	return nil
}

func (c *Client) removeNode(ctx context.Context, s catalog.Service, i int) error {
	node := fmt.Sprintf("node%d", i)
	leave := c.leaveScylla
	if s.Redpanda {
		leave = c.leaveRedpanda
	}
	if err := leave(ctx, s, s.Project()+"-"+node+"-1"); err != nil {
		return err
	}
	if _, err := c.compose(ctx, s, "rm", "--stop", "--force", node); err != nil {
		return err
	}
	_, err := c.docker(ctx, "volume", "rm", fmt.Sprintf("%s_data%d", s.Project(), i))
	return err
}

// leaveScylla makes a node hand over its data and leave the cluster. It does
// nothing if the node has left already, as when labctl was closed half way.
func (c *Client) leaveScylla(ctx context.Context, s catalog.Service, container string) error {
	ip, err := c.docker(ctx, "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", container)
	if err != nil {
		return err
	}
	address := strings.TrimSpace(string(ip))
	if address == "" {
		return errors.New("it is not running")
	}
	members, err := c.docker(ctx, "exec", s.Container(), "nodetool", "status")
	if err != nil {
		return err
	}
	if !slices.Contains(strings.Fields(string(members)), address) {
		return nil
	}
	if _, err := c.docker(ctx, "exec", container, "nodetool", "decommission"); err != nil {
		return fmt.Errorf("it stays, because the other nodes cannot take over its data: %w", err)
	}
	return nil
}

// Down stops a service and removes its containers. Volumes are kept.
func (c *Client) Down(ctx context.Context, s catalog.Service) error {
	ctx, cancel := context.WithTimeout(ctx, downTimeout)
	defer cancel()
	_, err := c.compose(ctx, s, "down")
	return err
}

// Reset removes a service's containers and its volumes.
func (c *Client) Reset(ctx context.Context, s catalog.Service) error {
	ctx, cancel := context.WithTimeout(ctx, downTimeout)
	defer cancel()
	_, err := c.compose(ctx, s, "down", "--volumes")
	return err
}

// Ports returns every TCP port that the service publishes on the host when it
// starts.
func (c *Client) Ports(ctx context.Context, s catalog.Service) ([]int, error) {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	out, err := c.compose(ctx, s, "config", "--format", "json")
	if err != nil {
		return nil, err
	}
	var file struct {
		Services map[string]struct {
			Ports []struct{ Published, Protocol string }
		}
	}
	if err := json.Unmarshal(out, &file); err != nil {
		return nil, fmt.Errorf("read compose config: %w", err)
	}
	nodes, err := c.nodesToStart(ctx, s)
	if err != nil {
		return nil, err
	}
	var ports []int
	for name, service := range file.Services {
		if i, err := strconv.Atoi(strings.TrimPrefix(name, "node")); err == nil && s.MaxNodes > 0 && i > nodes {
			continue // not used at this size
		}
		for _, p := range service.Ports {
			// Not a number if Docker picks the port.
			if n, err := strconv.Atoi(p.Published); err == nil && n != 0 && p.Protocol != "udp" {
				ports = append(ports, n)
			}
		}
	}
	slices.Sort(ports)
	return slices.Compact(ports), nil
}

// Shell returns the command that opens the service's interactive shell.
func (c *Client) Shell(s catalog.Service) *exec.Cmd {
	if s.File != "" {
		cmd := c.command(context.Background(), s, append([]string{"exec", s.ShellService}, s.Shell...)...)
		cmd.Stdin = nil // the terminal
		return cmd
	}
	return exec.Command(c.bin, inContainer(s, "-it", s.Container(), s.Shell...)...)
}

// inContainer returns the arguments for running a command in a service's container.
func inContainer(s catalog.Service, flags, container string, command ...string) []string {
	args := []string{"exec", flags}
	for _, v := range s.Env {
		args = append(args, "--env", v)
	}
	return append(append(args, container), command...)
}

func (c *Client) docker(ctx context.Context, args ...string) ([]byte, error) {
	return run(ctx, exec.CommandContext(ctx, c.bin, args...))
}

func (c *Client) compose(ctx context.Context, s catalog.Service, args ...string) ([]byte, error) {
	return run(ctx, c.command(ctx, s, args...))
}

// command prepares a docker compose command for a service.
func (c *Client) command(ctx context.Context, s catalog.Service, args ...string) *exec.Cmd {
	base := []string{"compose", "--progress", "quiet", "--project-name", s.Project()}
	if s.File != "" {
		// Run the user's file as if from its own folder, so that relative paths
		// and its .env work.
		dir := filepath.Dir(s.File)
		base = append(base, "--project-directory", dir, "--file", s.File)
		cmd := exec.CommandContext(ctx, c.bin, append(base, args...)...)
		cmd.Dir = dir
		return cmd
	}
	if s.MaxNodes > 0 {
		base = append(base, "--profile", "*") // see every node, not just the usual ones
	}
	// Ignore any .env in the current folder.
	base = append(base, "--env-file", "/dev/null", "--file", "-")
	cmd := exec.CommandContext(ctx, c.bin, append(base, args...)...)
	cmd.Stdin = bytes.NewReader(s.Compose)
	// Empty values make the compose file use its defaults.
	port := ""
	if s.Port != 0 {
		port = strconv.Itoa(s.Port)
	}
	cpus := ""
	if s.CPUs != 0 {
		cpus = strconv.Itoa(s.CPUs)
	}
	cmd.Env = append(os.Environ(), "LABCTL_PORT="+port, "LABCTL_IMAGE="+s.Image, "LABCTL_MEMORY="+s.Memory, "LABCTL_CPUS="+cpus)
	// Services that publish several ports count up from the first.
	for i := 2; i <= 9 && s.Port != 0; i++ {
		cmd.Env = append(cmd.Env, fmt.Sprintf("LABCTL_PORT_%d=%d", i, s.Port+i-1))
	}
	return cmd
}

func run(ctx context.Context, cmd *exec.Cmd) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// docker runs compose as a child process that can outlive it and hold the
	// output open; do not wait on that after a timeout.
	cmd.WaitDelay = time.Second

	err := cmd.Run()
	if err == nil {
		return stdout.Bytes(), nil
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("docker %s: %w", cmd.Args[1], ctx.Err())
	}
	if msg := withoutWarnings(stderr.String()); msg != "" {
		return nil, errors.New(msg)
	}
	return nil, fmt.Errorf("docker %s: %w", cmd.Args[1], err)
}

// withoutWarnings drops the warnings that compose logs next to the real error.
func withoutWarnings(stderr string) string {
	var keep []string
	for _, line := range strings.Split(stderr, "\n") {
		if !strings.HasPrefix(line, "time=") || !strings.Contains(line, " level=warning ") {
			keep = append(keep, line)
		}
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}

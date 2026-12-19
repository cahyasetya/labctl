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
	_, err := run(ctx, exec.CommandContext(ctx, c.bin, "version", "--format", "{{.Server.Version}}"))
	return err
}

// Status returns the current state of a service.
func (c *Client) Status(ctx context.Context, s catalog.Service) (State, error) {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	out, err := c.compose(ctx, s, "ps", "--all", "--format", "json")
	// compose lists the containers and then looks at each one, so it fails if
	// one is removed in between, as happens while a service stops.
	for try := 0; try < 5 && err != nil && strings.Contains(err.Error(), "No such container"); try++ {
		out, err = c.compose(ctx, s, "ps", "--all", "--format", "json")
	}
	if err != nil {
		return "", err
	}
	all, err := parsePS(out)
	if err != nil {
		return "", err
	}
	return stateOf(all), nil
}

// Up starts a service. It returns once the containers run, which is before the
// service is ready.
func (c *Client) Up(ctx context.Context, s catalog.Service) error {
	ctx, cancel := context.WithTimeout(ctx, upTimeout)
	defer cancel()
	_, err := c.compose(ctx, s, "up", "--detach")
	return err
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

// Ports returns every TCP port the service publishes on the host.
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
	var ports []int
	for _, service := range file.Services {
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
	return exec.Command(c.bin, append([]string{"exec", "-it", s.Container()}, s.Shell...)...)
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
	// Ignore any .env in the current folder.
	base = append(base, "--env-file", "/dev/null", "--file", "-")
	cmd := exec.CommandContext(ctx, c.bin, append(base, args...)...)
	cmd.Stdin = bytes.NewReader(s.Compose)
	// Empty values make the compose file use its defaults.
	port := ""
	if s.Port != 0 {
		port = strconv.Itoa(s.Port)
	}
	cmd.Env = append(os.Environ(), "LABCTL_PORT="+port, "LABCTL_IMAGE="+s.Image)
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

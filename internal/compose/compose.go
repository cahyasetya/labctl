// Package compose runs services through the docker compose CLI.
package compose

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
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
	_, err := c.run(ctx, nil, "version", "--format", "{{.Server.Version}}")
	return err
}

// Status returns the current state of a service.
func (c *Client) Status(ctx context.Context, s catalog.Service) (State, error) {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	out, err := c.compose(ctx, s, "ps", "--all", "--format", "json")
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

// Shell returns the command that opens the service's interactive shell.
func (c *Client) Shell(s catalog.Service) *exec.Cmd {
	return exec.Command(c.bin, append([]string{"exec", "-it", s.Container()}, s.Shell...)...)
}

func (c *Client) compose(ctx context.Context, s catalog.Service, args ...string) ([]byte, error) {
	base := []string{
		"compose",
		"--progress", "quiet",
		"--env-file", "/dev/null", // ignore any .env in the current folder
		"--project-name", s.Project(),
		"--file", "-",
	}
	return c.run(ctx, s.Compose, append(base, args...)...)
}

func (c *Client) run(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, c.bin, args...)
	cmd.Stdin = bytes.NewReader(stdin)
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
		return nil, fmt.Errorf("docker %s: %w", args[0], ctx.Err())
	}
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		return nil, errors.New(msg)
	}
	return nil, fmt.Errorf("docker %s: %w", args[0], err)
}

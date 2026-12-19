// Package engine reads live data from the Docker Engine API. Starting and
// stopping services is left to docker compose.
package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

const (
	projectLabel = "com.docker.compose.project"
	serviceLabel = "com.docker.compose.service"
	logTail      = "500"
	retryEvery   = 2 * time.Second
)

type summary = container.Summary

// Engine connects to Docker on first use, so it can be created while Docker
// is not running.
type Engine struct {
	mu  sync.Mutex
	cli *client.Client
}

// Details is live information about a compose project.
type Details struct {
	Memory uint64      // bytes, across all containers
	Ports  map[int]int // container port to host port
}

func (e *Engine) connect(ctx context.Context) (*client.Client, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cli != nil {
		return e.cli, nil
	}
	// The SDK ignores docker contexts, which Docker Desktop and others use to
	// point at their own socket, so ask the CLI.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}").Output()
	if err != nil {
		return nil, fmt.Errorf("find the docker address: %w", err)
	}
	cli, err := client.New(client.FromEnv, client.WithHost(strings.TrimSpace(string(out))))
	if err != nil {
		return nil, err
	}
	e.cli = cli
	return cli, nil
}

func (e *Engine) list(ctx context.Context, all bool, label string) (*client.Client, []container.Summary, error) {
	cli, err := e.connect(ctx)
	if err != nil {
		return nil, nil, err
	}
	res, err := cli.ContainerList(ctx, client.ContainerListOptions{
		All:     all,
		Filters: make(client.Filters).Add("label", label),
	})
	return cli, res.Items, err
}

// Details returns live information for every running compose project, by name.
func (e *Engine) Details(ctx context.Context) (map[string]Details, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cli, items, err := e.list(ctx, false, projectLabel)
	if err != nil {
		return nil, err
	}
	memory := make([]uint64, len(items))
	var wg sync.WaitGroup
	for i, c := range items {
		wg.Go(func() { memory[i] = memoryOf(ctx, cli, c.ID) })
	}
	wg.Wait()

	found := map[string]Details{}
	for i, c := range items {
		name := c.Labels[projectLabel]
		d := found[name]
		if d.Ports == nil {
			d.Ports = map[int]int{}
		}
		d.Memory += memory[i]
		for _, p := range c.Ports {
			if p.PublicPort != 0 {
				d.Ports[int(p.PrivatePort)] = int(p.PublicPort)
			}
		}
		found[name] = d
	}
	return found, nil
}

// memoryOf returns 0 if the container has gone in the meantime.
func memoryOf(ctx context.Context, cli *client.Client, id string) uint64 {
	res, err := cli.ContainerStats(ctx, id, client.ContainerStatsOptions{})
	if err != nil {
		return 0
	}
	defer res.Body.Close()
	var stats container.StatsResponse
	if json.NewDecoder(res.Body).Decode(&stats) != nil {
		return 0
	}
	// Leave out file cache that can be dropped, as `docker stats` does.
	usage, cache := stats.MemoryStats.Usage, stats.MemoryStats.Stats["inactive_file"]
	if cache < usage {
		return usage - cache
	}
	return usage
}

// PortHolder returns the running container that publishes a host port, and its
// compose project. Both are empty if there is none.
func (e *Engine) PortHolder(ctx context.Context, port int) (name, project string) {
	cli, err := e.connect(ctx)
	if err != nil {
		return "", ""
	}
	res, err := cli.ContainerList(ctx, client.ContainerListOptions{})
	if err != nil {
		return "", ""
	}
	for _, c := range res.Items {
		for _, p := range c.Ports {
			if int(p.PublicPort) == port && len(c.Names) > 0 {
				return strings.TrimPrefix(c.Names[0], "/"), c.Labels[projectLabel]
			}
		}
	}
	return "", ""
}

// Changes returns a channel that gets a value when a compose container changes
// state, and whenever the connection to Docker is made again. Bursts are
// merged. It runs for the life of the program.
func (e *Engine) Changes() <-chan struct{} {
	out := make(chan struct{}, 1)
	notify := func() {
		select {
		case out <- struct{}{}:
		default:
		}
	}
	go func() {
		for {
			if cli, err := e.connect(context.Background()); err == nil {
				ctx, cancel := context.WithCancel(context.Background())
				res := cli.Events(ctx, client.EventsListOptions{Filters: make(client.Filters).
					Add("type", "container").
					Add("label", projectLabel).
					Add("event", "start", "die", "destroy", "health_status", "pause", "unpause")})
				notify()
				for open := true; open; {
					select {
					case <-res.Messages:
						notify()
					case <-res.Err:
						open = false
					}
				}
				cancel()
			}
			time.Sleep(retryEvery)
		}
	}()
	return out
}

// Logs follows the logs of a container in a project, or of all of them if
// container is empty, starting with recent lines. The channel closes when the
// logs end or ctx is cancelled.
func (e *Engine) Logs(ctx context.Context, project, container string) (<-chan string, error) {
	cli, items, err := e.list(ctx, true, projectLabel+"="+project)
	if err != nil {
		return nil, err
	}
	if container != "" {
		items = slices.DeleteFunc(items, func(c summary) bool { return !slices.Contains(c.Names, "/"+container) })
	}
	if len(items) == 0 {
		return nil, errors.New("no logs, because the service has no container; start it first")
	}
	out := make(chan string, 1000)
	var wg sync.WaitGroup
	for _, c := range items {
		prefix := ""
		if len(items) > 1 {
			prefix = c.Labels[serviceLabel] + " | "
		}
		wg.Go(func() {
			if err := follow(ctx, cli, c.ID, prefix, out); err != nil && ctx.Err() == nil {
				select {
				case out <- prefix + "labctl: " + err.Error():
				case <-ctx.Done():
				}
			}
		})
	}
	go func() {
		wg.Wait()
		close(out)
	}()
	return out, nil
}

func follow(ctx context.Context, cli *client.Client, id, prefix string, out chan<- string) error {
	info, err := cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return err
	}
	logs, err := cli.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Follow: true, Tail: logTail,
	})
	if err != nil {
		return err
	}
	defer logs.Close()

	r, w := io.Pipe()
	defer r.Close()
	go func() {
		var err error
		if info.Container.Config != nil && info.Container.Config.Tty {
			_, err = io.Copy(w, logs)
		} else {
			_, err = stdcopy.StdCopy(w, w, logs)
		}
		w.CloseWithError(err) // nil becomes io.EOF
	}()
	lines := bufio.NewReader(r)
	for {
		line, err := lines.ReadString('\n')
		if line != "" {
			select {
			case out <- prefix + strings.TrimRight(line, "\r\n"):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

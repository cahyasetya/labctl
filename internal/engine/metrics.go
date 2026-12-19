package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// Container is a running container of a compose project.
type Container struct {
	Name, Project, Service string
	Collector              bool     // it reads the metrics of the others
	Ports                  []int    // inside the container, in order, if published
	Networks               []string // empty if it uses another container's
}

// Running lists the running containers of every compose project.
func (e *Engine) Running(ctx context.Context) ([]Container, error) {
	_, items, err := e.list(ctx, false, projectLabel)
	if err != nil {
		return nil, err
	}
	var all []Container
	for _, c := range items {
		if len(c.Names) == 0 {
			continue
		}
		found := Container{Name: strings.TrimPrefix(c.Names[0], "/"), Project: c.Labels[projectLabel],
			Service: c.Labels[serviceLabel], Collector: c.Labels["labctl.metrics"] == "true"}
		for _, p := range c.Ports {
			if p.PublicPort != 0 {
				found.Ports = append(found.Ports, int(p.PrivatePort))
			}
		}
		slices.Sort(found.Ports)
		found.Ports = slices.Compact(found.Ports) // listed again for IPv6
		if c.NetworkSettings != nil && !sharesNetwork(c) {
			for name := range c.NetworkSettings.Networks {
				found.Networks = append(found.Networks, name)
			}
		}
		all = append(all, found)
	}
	return all, nil
}

// sharesNetwork tells whether a container uses the network of another one.
func sharesNetwork(c container.Summary) bool {
	return strings.HasPrefix(c.HostConfig.NetworkMode, "container:")
}

// Connect adds a container to a network.
func (e *Engine) Connect(ctx context.Context, network, container string) error {
	cli, err := e.connect(ctx)
	if err != nil {
		return err
	}
	_, err = cli.NetworkConnect(ctx, network, client.NetworkConnectOptions{Container: container})
	return err
}

// Disconnect takes a container off a network.
func (e *Engine) Disconnect(ctx context.Context, network, container string) error {
	cli, err := e.connect(ctx)
	if err != nil {
		return err
	}
	_, err = cli.NetworkDisconnect(ctx, network, client.NetworkDisconnectOptions{Container: container, Force: true})
	return err
}

// WriteFile puts a file in a folder that exists in a container. It replaces an
// earlier one in one go, so that nothing reads half a file.
func (e *Engine) WriteFile(ctx context.Context, container, folder, name string, content []byte) error {
	cli, err := e.connect(ctx)
	if err != nil {
		return err
	}
	path, temporary := folder+"/"+name, name+".new"
	var archive bytes.Buffer
	w := tar.NewWriter(&archive)
	if err := w.WriteHeader(&tar.Header{Name: temporary, ModTime: time.Now(), Mode: 0o644, Size: int64(len(content))}); err != nil {
		return err
	}
	if _, err := w.Write(content); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	if _, err = cli.CopyToContainer(ctx, container, client.CopyToContainerOptions{DestinationPath: folder, Content: &archive}); err != nil {
		return err
	}
	move, err := cli.ExecCreate(ctx, container, client.ExecCreateOptions{User: "root", AttachStderr: true,
		Cmd: []string{"mv", "-f", folder + "/" + temporary, path}})
	if err != nil {
		return err
	}
	run, err := cli.ExecAttach(ctx, move.ID, client.ExecAttachOptions{})
	if err != nil {
		return err
	}
	defer run.Close()
	if _, err := io.Copy(io.Discard, run.Reader); err != nil { // ends when the command does
		return err
	}
	done, err := cli.ExecInspect(ctx, move.ID, client.ExecInspectOptions{})
	if err == nil && done.ExitCode != 0 {
		err = fmt.Errorf("rename %s in %s: exit code %d", path, container, done.ExitCode)
	}
	return err
}

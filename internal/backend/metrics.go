package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/cahyasetya/labctl/internal/catalog"
	"github.com/cahyasetya/labctl/internal/engine"
)

// target is an entry in the file that tells Prometheus what to read.
type target struct {
	Targets []string          `json:"targets"`
	Labels  map[string]string `json:"labels"`
}

// updateMetrics lets the running Grafana, if there is one, read every built-in
// service that runs: it joins their networks and gets a list of their nodes.
func (b *Backend) updateMetrics(ctx context.Context) error {
	b.metricsMu.Lock()
	defer b.metricsMu.Unlock()
	all, err := b.engine.Running(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, collector := range all {
		if !collector.Collector {
			continue
		}
		targets, networks := targetsFor(collector, all)
		for _, n := range networks {
			if !slices.Contains(collector.Networks, n) {
				errs = append(errs, b.engine.Connect(ctx, n, collector.Name))
			}
		}
		file, err := json.Marshal(targets)
		if err == nil {
			err = b.engine.WriteFile(ctx, collector.Name, "/etc/prometheus", "targets.json", file)
		}
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("update Grafana: %w", err)
	}
	return nil
}

// leaveNetwork takes Grafana off a service's network, which Docker cannot remove
// while it is used.
func (b *Backend) leaveNetwork(ctx context.Context, s catalog.Service) error {
	b.metricsMu.Lock()
	defer b.metricsMu.Unlock()
	all, err := b.engine.Running(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range all {
		if network := s.Project() + "_default"; c.Collector && c.Project != s.Project() && slices.Contains(c.Networks, network) {
			errs = append(errs, b.engine.Disconnect(ctx, network, c.Name))
		}
	}
	return errors.Join(errs...)
}

// targetsFor returns what a collector should read, and the networks it needs.
func targetsFor(collector engine.Container, all []engine.Container) (targets []target, networks []string) {
	targets = []target{} // not null in the file
	prefix := strings.TrimSuffix(collector.Project, "grafana")
	for _, s := range catalog.All() {
		for _, c := range all {
			if c.Project != prefix+s.Name {
				continue
			}
			for _, m := range s.Metrics {
				if strings.TrimRight(c.Service, "0123456789") != m.Containers {
					continue
				}
				networks = append(networks, c.Networks...)
				if m.Nodes == nil {
					targets = append(targets, newTarget(s.Name, c.Service, c.Name, m.Port, m))
				}
				for i, node := range m.Nodes {
					if i < len(c.Ports) {
						targets = append(targets, newTarget(s.Name, node, c.Name, c.Ports[i], m))
					}
				}
			}
		}
	}
	slices.Sort(networks)
	return targets, slices.Compact(networks)
}

func newTarget(service, node, container string, port int, m catalog.Scrape) target {
	address := fmt.Sprintf("%s:%d", container, port)
	labels := map[string]string{"service": service, "node": node, "instance": address}
	switch m.Exporter {
	case "redis":
		labels["__metrics_path__"], labels["__param_target"] = "/scrape", "redis://"+address
		address = "localhost:9121"
	case "postgres":
		labels["__metrics_path__"], labels["__param_target"] = "/probe", address+"/dev"
		labels["__param_auth_module"] = "dev"
		address = "localhost:9187"
	default:
		labels["__metrics_path__"] = m.Path
	}
	return target{[]string{address}, labels}
}

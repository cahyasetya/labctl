package backend

import (
	"reflect"
	"testing"

	"github.com/cahyasetya/labctl/internal/engine"
)

func TestTargetsFor(t *testing.T) {
	collector := engine.Container{Name: "p", Project: "x-grafana", Service: "prometheus", Collector: true}
	targets, networks := targetsFor(collector, []engine.Container{
		collector,
		{Name: "pg", Project: "x-postgres", Service: "postgres", Networks: []string{"x-postgres_default"}},
		{Name: "rp2", Project: "x-redpanda", Service: "node2", Networks: []string{"x-redpanda_default"}},
		{Name: "net", Project: "x-redis-cluster", Service: "network", Ports: []int{8001, 8002}, Networks: []string{"x-redis-cluster_default"}},
		{Name: "n1", Project: "x-redis-cluster", Service: "node1"},                              // read through the one above
		{Name: "other", Project: "labctl-redis", Service: "redis", Networks: []string{"other"}}, // next to another Grafana
	})
	got := map[string]string{}
	for _, x := range targets {
		got[x.Labels["service"]+" "+x.Labels["node"]] = x.Targets[0] + x.Labels["__metrics_path__"] + " " + x.Labels["__param_target"]
	}
	if want := map[string]string{
		"postgres postgres":   "localhost:9187/probe pg:5432/dev",
		"redpanda node2":      "rp2:9644/public_metrics ",
		"redis-cluster node1": "localhost:9121/scrape redis://net:8001",
		"redis-cluster node2": "localhost:9121/scrape redis://net:8002",
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
	if want := []string{"x-postgres_default", "x-redis-cluster_default", "x-redpanda_default"}; !reflect.DeepEqual(networks, want) {
		t.Errorf("networks %v, want %v", networks, want)
	}
}

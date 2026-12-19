// Package catalog defines the services labctl can run.
package catalog

import (
	"bytes"
	_ "embed"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	//go:embed postgres.yaml
	postgres []byte
	//go:embed postgres-ha.yaml
	postgresHA []byte
	//go:embed scylla.yaml
	scylla []byte
	//go:embed scylla-cluster.yaml
	scyllaCluster []byte
	//go:embed redpanda.yaml
	redpanda []byte
	//go:embed redis.yaml
	redis []byte
	//go:embed redis-sentinel.yaml
	redisSentinel []byte
	//go:embed redis-cluster.yaml
	redisCluster []byte
	//go:embed grafana.yaml
	grafana []byte
)

// Service is something labctl can run: a built-in one, or the user's own
// compose file.
type Service struct {
	Name  string
	Port  int      // main port on the host; 0 if not known
	URL   string   // connection URL, with {port} for the port; may be empty
	Shell []string // interactive command to run in a container; may be empty

	// Built-in services only.
	Compose       []byte // compose file contents
	ContainerPort int    // what Port leads to inside the container; 0 if it is always the same as Port
	Image         string // replaces the default image if set
	Memory        string // for each node, such as 512M or 2G; empty is the default
	CPUs          int    // cores for each node; 0 is the default
	// It cannot start with fewer cores than before while it has data. The
	// default is 1.
	KeepsCores bool
	Note       string // extra advice on connecting, with {port} and {port2}
	// Commands for managing the service, to show as examples in a shell on any
	// of its nodes. They change nothing.
	Tools []string
	// Instead of Tools, for the nodes with this name before their number.
	ToolsFor map[string][]string
	Env      []string // extra variables for shells, as NAME=value
	Role     string   // script that prints a node's role, if the nodes differ

	// Where Grafana's Prometheus reads the service's numbers.
	Metrics []Scrape

	// Built-in clusters only. Their compose services are called node1, node2 and
	// so on, with volumes data1, data2 and so on.
	Nodes    int // how many to create at the first start
	MaxNodes int
	Redpanda bool // nodes leave the Redpanda way instead of the Scylla way
	// Each node has its own host port, counting up from Port. Otherwise only the
	// first node can be reached.
	PortPerNode bool

	// Compose service that Shell runs in. For built-in services it can be left
	// empty if it is the same as Name.
	ShellService string

	File string // absolute path of the compose file; the user's own services only
}

// Scrape is a source of metrics in some of a service's containers.
type Scrape struct {
	Containers string // compose service, without the number at the end
	Port       int
	Path       string
	Exporter   string // redis or postgres, which are read through a helper
	// Instead of Port, for a container that several nodes share the network of:
	// the nodes in the order of their ports.
	Nodes []string
}

// Project is the compose project the service runs in.
func (s Service) Project() string { return "labctl-" + s.Name }

// Container is the name of the container that a built-in service's Shell runs in.
func (s Service) Container() string {
	service := s.ShellService
	if service == "" {
		service = s.Name
	}
	return s.Project() + "-" + service + "-1"
}

var nodeName = regexp.MustCompile(`^(node|sentinel)[0-9]+$`)

// IsNode tells whether a compose service is a node, and not a helper that a
// built-in cluster needs, such as its proxy.
func (s Service) IsNode(name string) bool {
	return s.File != "" || s.ShellService == "" || name == s.ShellService || nodeName.MatchString(name)
}

// ToolsOn returns the example commands for a node.
func (s Service) ToolsOn(node string) []string {
	if tools, ok := s.ToolsFor[strings.TrimRight(node, "0123456789")]; ok {
		return tools
	}
	return s.Tools
}

// Address is the connection URL on the given host port.
func (s Service) Address(port int) string { return fillPorts(s.URL, port) }

// Advice is the Note on the given host port.
func (s Service) Advice(port int) string { return fillPorts(s.Note, port) }

// fillPorts puts port in place of {port} and the one after it in place of
// {port2}.
func fillPorts(text string, port int) string {
	return strings.NewReplacer("{port}", strconv.Itoa(port), "{port2}", strconv.Itoa(port+1)).Replace(text)
}

// PortCount is how many ports in a row a built-in service can use, from Port.
func (s Service) PortCount() int {
	n := 1
	for bytes.Contains(s.Compose, fmt.Appendf(nil, "${LABCTL_PORT_%d:", n+1)) {
		n++
	}
	return n
}

// Addresses is the connection URL for a cluster of the given size: one address
// for each node that can be reached, separated by commas.
func (s Service) Addresses(port, nodes int) string {
	if !s.PortPerNode {
		return s.Address(port)
	}
	all := make([]string, nodes)
	for i := range all {
		all[i] = s.Address(port + i)
	}
	return strings.Join(all, ",")
}

const redisRole = `redis-cli -p $PORT role | head -n 1 | sed 's/master/primary/; s/slave/replica/'`

// All returns the built-in services in display order.
func All() []Service {
	return []Service{
		{Name: "postgres", Port: 5432, ContainerPort: 5432, Compose: postgres,
			URL: "postgres://dev:dev@localhost:{port}/dev", Shell: []string{"psql", "-U", "dev", "dev"},
			Tools:   []string{"psql -U dev dev", "pg_dump -U dev dev"},
			Metrics: []Scrape{{Containers: "postgres", Port: 5432, Exporter: "postgres"}}},
		{Name: "postgres-ha", Port: 5433, ContainerPort: 5432, Compose: postgresHA,
			URL: "postgres://dev:dev@localhost:{port}/dev", ShellService: "node1", Shell: []string{"psql", "postgres://dev:dev@haproxy/dev"},
			Note:    "Read-only replicas: postgres://dev:dev@localhost:{port2}/dev",
			Tools:   []string{"chpst -u postgres patronictl -c /etc/patroni.yml list", "chpst -u postgres patronictl -c /etc/patroni.yml history", "psql postgres://dev:dev@haproxy/dev"},
			Role:    `curl -fs localhost:8008/patroni | sed -n 's/.*"role": "\([a-z_]*\)".*/\1/p'`,
			Metrics: []Scrape{{Containers: "node", Port: 5432, Exporter: "postgres"}, {Containers: "node", Port: 8008, Path: "/metrics"}}},
		{Name: "scylla", Port: 9042, ContainerPort: 9042, Compose: scylla,
			URL: "127.0.0.1:{port}", Shell: []string{"cqlsh", "127.0.0.1"},
			Tools:   []string{"nodetool status", "cqlsh 127.0.0.1"},
			Metrics: []Scrape{{Containers: "scylla", Port: 9180, Path: "/metrics"}}, KeepsCores: true},
		{Name: "scylla-cluster", Port: 9043, ContainerPort: 9042, Compose: scyllaCluster,
			URL: "127.0.0.1:{port}", ShellService: "node1", Shell: []string{"cqlsh", "127.0.0.1"},
			Tools:   []string{"nodetool status", "nodetool describecluster", "cqlsh 127.0.0.1"},
			Metrics: []Scrape{{Containers: "node", Port: 9180, Path: "/metrics"}}, KeepsCores: true,
			Nodes: 3, MaxNodes: 5, Note: "Set your driver to use only this address; the README shows how."},
		{Name: "redpanda", Port: 9092, ContainerPort: 9092, Compose: redpanda,
			URL: "localhost:{port}", ShellService: "node1", Shell: []string{"bash"}, Env: []string{"RPK_BROKERS=node1:29092,node2:29092,node3:29092"},
			Tools:   []string{"rpk cluster info", "rpk cluster health", "rpk topic list", "rpk group list"},
			Metrics: []Scrape{{Containers: "node", Port: 9644, Path: "/public_metrics"}},
			Nodes:   3, MaxNodes: 5, Redpanda: true, PortPerNode: true, Note: "Works with any Kafka client."},
		{Name: "redis", Port: 6379, ContainerPort: 6379, Compose: redis,
			URL: "redis://localhost:{port}", Shell: []string{"redis-cli"},
			Tools:   []string{"redis-cli info", "redis-cli"},
			Metrics: []Scrape{{Containers: "redis", Port: 6379, Exporter: "redis"}}},
		// The nodes listed are the sentinels. The shell opens on the primary.
		{Name: "redis-sentinel", Port: 26379, Compose: redisSentinel,
			URL: "127.0.0.1:{port}", ShellService: "sentinel1",
			Shell:    []string{"sh", "-c", `exec redis-cli -p "$(redis-cli -p "$PORT" sentinel get-master-addr-by-name mymaster | tail -n 1)"`},
			Tools:    []string{"redis-cli -p $PORT sentinel masters", "redis-cli -p $PORT sentinel replicas mymaster", "redis-cli -p $PORT sentinel ckquorum mymaster"},
			ToolsFor: map[string][]string{"node": {"redis-cli -p $PORT info replication", "redis-cli -p $PORT"}}, Role: redisRole,
			Metrics: []Scrape{{Containers: "network", Exporter: "redis", Nodes: []string{"sentinel1", "sentinel2", "sentinel3", "node1", "node2", "node3"}}},
			Nodes:   3, PortPerNode: true, Note: "These are the sentinels. Give them to a client that supports Sentinel, with mymaster as the primary's name."},
		{Name: "redis-cluster", Port: 7001, Compose: redisCluster,
			URL: "127.0.0.1:{port}", ShellService: "node1", Shell: []string{"sh", "-c", `exec redis-cli -c -p "$PORT"`},
			Tools: []string{"redis-cli --cluster check 127.0.0.1:$PORT", "redis-cli -c -p $PORT cluster nodes"}, Role: redisRole,
			Metrics: []Scrape{{Containers: "network", Exporter: "redis", Nodes: []string{"node1", "node2", "node3", "node4", "node5", "node6"}}},
			Nodes:   6, PortPerNode: true, Note: "Use a client in cluster mode."},
		{Name: "grafana", Port: 3000, ContainerPort: 3000, Compose: grafanaCompose(),
			URL: "http://localhost:{port}", ShellService: "grafana", Shell: []string{"bash"},
			Tools: []string{"grafana --version", "curl -s localhost:3000/api/health"},
			Note:  "Open this in your browser. It shows every built-in service that runs."},
	}
}

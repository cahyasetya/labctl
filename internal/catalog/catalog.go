// Package catalog defines the services labctl can run.
package catalog

import (
	_ "embed"
	"fmt"
)

var (
	//go:embed postgres.yaml
	postgres []byte
	//go:embed scylla.yaml
	scylla []byte
	//go:embed kafka.yaml
	kafka []byte
	//go:embed redis.yaml
	redis []byte
)

// Service is one entry in the catalog.
type Service struct {
	Name    string
	Port    int      // main port, the same on the host and in the container
	Compose []byte   // compose file contents
	URL     string   // connection URL with %d for the port
	Shell   []string // interactive command to run in the container
}

// Container is the name compose gives the service's main container.
func (s Service) Container() string { return s.Project() + "-" + s.Name + "-1" }

// Address is the connection URL on the given host port.
func (s Service) Address(port int) string { return fmt.Sprintf(s.URL, port) }

// Project is the compose project the service runs in.
func (s Service) Project() string { return "labctl-" + s.Name }

// All returns the built-in services in display order.
func All() []Service {
	return []Service{
		{Name: "postgres", Port: 5432, Compose: postgres,
			URL: "postgres://dev:dev@localhost:%d/dev", Shell: []string{"psql", "-U", "dev", "dev"}},
		{Name: "scylla", Port: 9042, Compose: scylla,
			URL: "127.0.0.1:%d", Shell: []string{"cqlsh", "127.0.0.1"}},
		{Name: "kafka", Port: 9092, Compose: kafka,
			URL: "localhost:%d", Shell: []string{"sh", "-c", "cd /opt/kafka/bin && exec bash"}},
		{Name: "redis", Port: 6379, Compose: redis,
			URL: "redis://localhost:%d", Shell: []string{"redis-cli"}},
	}
}

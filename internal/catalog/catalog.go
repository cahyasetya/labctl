// Package catalog defines the services labctl can run.
package catalog

import _ "embed"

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
	Port    int    // main port on the host
	Compose []byte // compose file contents
}

// Project is the compose project the service runs in.
func (s Service) Project() string { return "labctl-" + s.Name }

// All returns the built-in services in display order.
func All() []Service {
	return []Service{
		{Name: "postgres", Port: 5432, Compose: postgres},
		{Name: "scylla", Port: 9042, Compose: scylla},
		{Name: "kafka", Port: 9092, Compose: kafka},
		{Name: "redis", Port: 6379, Compose: redis},
	}
}

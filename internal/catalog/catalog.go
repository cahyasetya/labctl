// Package catalog defines the services labctl can run.
package catalog

import _ "embed"

//go:embed postgres.yaml
var postgres []byte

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
	}
}

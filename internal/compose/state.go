package compose

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// State is the condition of a service as a whole.
type State string

const (
	Stopped   State = "stopped"
	Starting  State = "starting"
	Ready     State = "ready"
	Unhealthy State = "unhealthy"
	Failed    State = "failed"
)

type container struct {
	State    string
	Health   string
	ExitCode int
}

// parsePS reads `docker compose ps --format json`, which is one object per
// line in current releases and a single array in older ones.
func parsePS(out []byte) ([]container, error) {
	out = bytes.TrimSpace(out)
	var all []container
	if bytes.HasPrefix(out, []byte("[")) {
		if err := json.Unmarshal(out, &all); err != nil {
			return nil, fmt.Errorf("read compose status: %w", err)
		}
		return all, nil
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var c container
		err := dec.Decode(&c)
		if errors.Is(err, io.EOF) {
			return all, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read compose status: %w", err)
		}
		all = append(all, c)
	}
}

// stateOf combines containers into one state; the worst one wins. A cleanly
// stopped container counts only when nothing else is running, so one-off
// setup containers do not hide a running service.
func stateOf(all []container) State {
	rank := map[State]int{Stopped: 0, Ready: 1, Starting: 2, Unhealthy: 3, Failed: 4}
	worst := Stopped
	for _, c := range all {
		if s := c.state(); rank[s] > rank[worst] {
			worst = s
		}
	}
	return worst
}

func (c container) state() State {
	switch c.State {
	case "running":
		switch c.Health {
		case "starting":
			return Starting
		case "unhealthy":
			return Unhealthy
		}
		return Ready // healthy, or no healthcheck to wait for
	case "paused":
		return Unhealthy
	case "restarting", "dead":
		return Failed
	case "exited":
		if c.ExitCode != 0 && c.ExitCode != 143 { // 143: asked to stop (SIGTERM)
			return Failed
		}
	}
	return Stopped
}

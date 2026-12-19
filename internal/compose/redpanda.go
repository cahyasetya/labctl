package compose

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cahyasetya/labctl/internal/catalog"
)

const leaveTimeout = 5 * time.Minute

// checkCopies returns an error if a topic keeps more copies than there would be
// brokers. Redpanda would accept the request, but the broker would never finish
// leaving.
func (c *Client) checkCopies(ctx context.Context, s catalog.Service, brokers int) error {
	out, err := c.rpk(ctx, s, "topic", "list", "--internal")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line) // name, partitions, replicas
		if len(f) < 3 {
			continue
		}
		copies, err := strconv.Atoi(f[2])
		if err != nil || copies <= brokers {
			continue
		}
		what := "topic " + f[0] + " keeps"
		if f[0] == "__consumer_offsets" {
			what = "Redpanda's consumer group data keeps"
		}
		return fmt.Errorf("%s %d copies, so there have to be at least %d brokers; reset the service to start smaller", what, copies, copies)
	}
	return nil
}

// leaveRedpanda makes a broker hand over its data and waits until it has left
// the cluster. It does nothing if the broker has left already, as when labctl
// was closed half way.
func (c *Client) leaveRedpanda(ctx context.Context, s catalog.Service, container string) error {
	var node struct {
		ID *int `json:"node_id"`
	}
	if err := c.admin(ctx, container, "node_config", &node); err != nil {
		return err
	}
	if node.ID == nil {
		return errors.New("it does not know its id")
	}
	// Ask through the admin API: rpk reports success even when it refuses, which
	// it does for a broker that has only just joined. Ask again for as long as
	// the broker does not start to leave.
	var refused error
	err := poll(ctx, leaveTimeout, func() (bool, error) {
		status, err := c.membership(ctx, s, *node.ID)
		if err != nil || status == "" {
			return true, err
		}
		if status == "active" {
			refused = c.change(ctx, s, *node.ID, "decommission")
		}
		return false, nil
	})
	if !errors.Is(err, errPollTimeout) {
		return err
	}
	if refused != nil {
		return fmt.Errorf("it stays, because the cluster refused to let it go: %w", refused)
	}
	if err := c.change(ctx, s, *node.ID, "recommission"); err != nil {
		return fmt.Errorf("it could not hand over its data in time, and could not be put back: %w", err)
	}
	return errors.New("it stays, because it could not hand over its data in time")
}

// change asks the cluster to decommission or recommission a broker.
func (c *Client) change(ctx context.Context, s catalog.Service, id int, action string) error {
	_, err := c.docker(ctx, "exec", s.Container(), "curl", "-sSf", "--max-time", "10", "-X", "PUT",
		fmt.Sprintf("localhost:9644/v1/brokers/%d/%s", id, action))
	return err
}

// membership returns a broker's status in the cluster, or "" if it is not in it.
func (c *Client) membership(ctx context.Context, s catalog.Service, id int) (string, error) {
	var brokers []struct {
		ID     int    `json:"node_id"`
		Status string `json:"membership_status"`
	}
	if err := c.admin(ctx, s.Container(), "brokers", &brokers); err != nil {
		return "", err
	}
	if len(brokers) == 0 {
		return "", errors.New("the cluster lists no brokers")
	}
	for _, b := range brokers {
		if b.ID == id {
			return b.Status, nil
		}
	}
	return "", nil
}

// admin reads from the admin API of the broker in a container.
func (c *Client) admin(ctx context.Context, container, path string, into any) error {
	out, err := c.docker(ctx, "exec", container, "curl", "-sSf", "--max-time", "10", "localhost:9644/v1/"+path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(out, into); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	return nil
}

// rpk runs Redpanda's command line tool in the first broker.
func (c *Client) rpk(ctx context.Context, s catalog.Service, args ...string) ([]byte, error) {
	return c.docker(ctx, append([]string{"exec", s.Container(), "rpk", "-X", "brokers=node1:29092"}, args...)...)
}

var errPollTimeout = errors.New("timed out")

// poll calls done until it returns true or an error, or the limit passes.
func poll(ctx context.Context, limit time.Duration, done func() (bool, error)) error {
	for deadline := time.Now().Add(limit); ; {
		ok, err := done()
		if ok || err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return errPollTimeout
		}
		select {
		case <-time.After(500 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

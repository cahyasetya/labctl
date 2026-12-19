package engine

import (
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
)

func TestUsageBetweenSamples(t *testing.T) {
	sample := func(at int64, cpu, system, rx, write uint64) container.StatsResponse {
		return container.StatsResponse{
			Read:        time.Unix(at, 0),
			CPUStats:    container.CPUStats{CPUUsage: container.CPUUsage{TotalUsage: cpu}, SystemUsage: system, OnlineCPUs: 4},
			MemoryStats: container.MemoryStats{Usage: 100, Limit: 200, Stats: map[string]uint64{"inactive_file": 30}},
			PidsStats:   container.PidsStats{Current: 3},
			Networks:    map[string]container.NetworkStats{"a": {RxBytes: rx}, "b": {RxBytes: rx, TxBytes: 5}},
			BlkioStats:  container.BlkioStats{IoServiceBytesRecursive: []container.BlkioStatEntry{{Op: "Write", Value: write}, {Op: "read", Value: 7}}},
		}
	}
	first, second := sample(10, 100, 1000, 50, 400), sample(12, 300, 1800, 150, 1400)
	if got, want := usageBetween(first, second), (Usage{CPU: 100, Memory: 70, Network: true, NetIn: 100, DiskWrite: 500, Processes: 3, Cores: 4, MemoryLimit: 200}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	onlyMemory := Usage{Memory: 70, Network: true, Processes: 3, Cores: 4, MemoryLimit: 200}
	if got := usageBetween(container.StatsResponse{}, first); got != onlyMemory {
		t.Errorf("first sample: %+v", got)
	}
	// After a restart the counters are lower than before.
	if got := usageBetween(second, sample(13, 10, 2000, 5, 10)); got != onlyMemory {
		t.Errorf("restarted: %+v", got)
	}
	if got := usageBetween(second, container.StatsResponse{}); got != (Usage{}) {
		t.Errorf("stopped: %+v", got)
	}
}

package engine

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// Usage is what containers are using now. Memory is 0 until it is known.
type Usage struct {
	CPU                 float64 // percent of one core, so it can go over 100
	Memory              uint64  // bytes
	Network             bool    // false if it uses another container's network
	NetIn, NetOut       uint64  // bytes per second
	DiskRead, DiskWrite uint64  // bytes per second
	Processes           uint64
	Cores               int    // how many it can use
	MemoryLimit         uint64 // bytes
}

// Plus is what both use together.
func (u Usage) Plus(v Usage) Usage {
	return Usage{
		CPU: u.CPU + v.CPU, Memory: u.Memory + v.Memory, Network: u.Network || v.Network,
		NetIn: u.NetIn + v.NetIn, NetOut: u.NetOut + v.NetOut,
		DiskRead: u.DiskRead + v.DiskRead, DiskWrite: u.DiskWrite + v.DiskWrite,
		Processes: u.Processes + v.Processes,
		// Containers share the machine, so these do not add up.
		Cores: max(u.Cores, v.Cores), MemoryLimit: max(u.MemoryLimit, v.MemoryLimit),
	}
}

// usageOf returns the newest usage of a container. The first call starts
// watching it, which ends when the container is removed.
func (e *Engine) usageOf(cli *client.Client, id string) Usage {
	e.usageMu.Lock()
	defer e.usageMu.Unlock()
	u, watched := e.usage[id]
	if !watched {
		if e.usage == nil {
			e.usage = map[string]Usage{}
		}
		e.usage[id] = Usage{}
		go e.watch(cli, id)
	}
	return u
}

// watch follows the stats that Docker sends about once a second.
func (e *Engine) watch(cli *client.Client, id string) {
	defer func() {
		e.usageMu.Lock()
		defer e.usageMu.Unlock()
		delete(e.usage, id)
	}()
	res, err := cli.ContainerStats(context.Background(), id, client.ContainerStatsOptions{Stream: true})
	if err != nil {
		return
	}
	defer res.Body.Close()
	var last container.StatsResponse
	for stream := json.NewDecoder(res.Body); ; {
		var now container.StatsResponse
		if stream.Decode(&now) != nil {
			return
		}
		u := usageBetween(last, now)
		last = now
		e.usageMu.Lock()
		e.usage[id] = u
		e.usageMu.Unlock()
	}
}

// usageBetween works out usage from two samples in a row. last is empty for the
// first one, and now is empty while the container is stopped.
func usageBetween(last, now container.StatsResponse) Usage {
	u := Usage{Memory: now.MemoryStats.Usage, Network: len(now.Networks) > 0, Processes: now.PidsStats.Current,
		Cores: int(now.CPUStats.OnlineCPUs), MemoryLimit: now.MemoryStats.Limit}
	// Leave out file cache that can be dropped, as `docker stats` does.
	if cache := now.MemoryStats.Stats["inactive_file"]; cache < u.Memory {
		u.Memory -= cache
	}
	if last.Read.IsZero() || !now.Read.After(last.Read) {
		return u
	}
	cpu := since(last.CPUStats.CPUUsage.TotalUsage, now.CPUStats.CPUUsage.TotalUsage)
	if system := since(last.CPUStats.SystemUsage, now.CPUStats.SystemUsage); system > 0 {
		u.CPU = float64(cpu) / float64(system) * float64(now.CPUStats.OnlineCPUs) * 100
	}
	perSecond := func(total func(container.StatsResponse) uint64) uint64 {
		return uint64(float64(since(total(last), total(now))) / now.Read.Sub(last.Read).Seconds())
	}
	u.NetIn = perSecond(func(s container.StatsResponse) (n uint64) {
		for _, net := range s.Networks {
			n += net.RxBytes
		}
		return n
	})
	u.NetOut = perSecond(func(s container.StatsResponse) (n uint64) {
		for _, net := range s.Networks {
			n += net.TxBytes
		}
		return n
	})
	disk := func(op string) func(container.StatsResponse) uint64 {
		return func(s container.StatsResponse) (n uint64) {
			for _, e := range s.BlkioStats.IoServiceBytesRecursive {
				if strings.EqualFold(e.Op, op) {
					n += e.Value
				}
			}
			return n
		}
	}
	u.DiskRead, u.DiskWrite = perSecond(disk("read")), perSecond(disk("write"))
	return u
}

// since is how much a counter grew. Counters start again at 0 on a restart.
func since(last, now uint64) uint64 {
	if now < last {
		return 0
	}
	return now - last
}

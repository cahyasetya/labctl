# labctl

A terminal app for running local dev infrastructure (Postgres, ScyllaDB, Redpanda,
Redis, Grafana) on Docker.

## Requirements

- Go (the version in `go.mod`; newer Go installs fetch it automatically)
- Docker with Compose v2

## Install

```sh
brew install cahyasetya/tap/labctl
```

Or download the file for your system from the repo's releases, unpack it, and put
`labctl` on your `PATH`. Or build it from a clone with `make build`, which
writes `bin/labctl`.

## Keys

| Key | Does |
|---|---|
| `enter` | list its nodes with their status and role; `e` there opens a shell on one, `l` follows its logs, `d` shows its live graphs |
| `d` | live dashboard: graphs of CPU, memory, network and disk |
| `s` | start or stop the selected service |
| `l` | follow its logs |
| `e` | open its shell: `psql`, `cqlsh`, `redis-cli`, or `bash` with `rpk` for Redpanda |
| `c` | copy its connection URL |
| `R` | reset: delete its containers and data, after you confirm |
| `n` | change the number of nodes of `scylla-cluster` or `redpanda` |
| `E` | edit the config file, for example to change memory or ports |
| `?` | list every key |
| `q` | quit; services keep running |

## Nodes and admin tools

A cluster starts and stops as one service. Press `enter` on it to see its nodes,
and which is the primary. `e` opens a shell on the selected node, with the admin
tools already there: `psql` and `patronictl`, `nodetool` and `cqlsh`, `rpk`, or
`redis-cli`. The shell starts by showing a few commands that work on that node.

## Live usage

The list shows the CPU and memory that each service uses now, updated every
second, with network and disk traffic below for the selected one. Press `enter`
to see the same for each node. CPU is a percentage of one core, as in
`docker stats`, so it can go over 100%.

Press `d` for a dashboard with graphs of the last minutes: CPU, memory, network
and disk, for everything together or the selected service. `enter` goes into its
containers and `o` puts the busiest first. A wider window shows more time, up to
10 minutes, counted from when you opened labctl. For longer periods and for what
happens inside a database, use [Grafana](#grafana).

## Grafana

Start `grafana` and open <http://localhost:3000>; there is no login. Its
dashboard shows every built-in service that runs, node by node, whichever you
start first. Numbers arrive within about 20 seconds and are kept for 7 days.

They come from Prometheus, which is part of the service. To make your own graphs,
use Explore or add a dashboard: every number has a `service` and a `node` label.
Your own compose files are not read.

If something else uses port 3000, choose another one under [Config](#config).

## Postgres with failover

`postgres-ha` runs three Postgres nodes. [Patroni](https://patroni.readthedocs.io)
keeps one of them the primary and the others as read-only replicas. Two
addresses stay the same whichever node is the primary:

- primary: `postgres://dev:dev@localhost:5433/dev`
- replicas: `postgres://dev:dev@localhost:5434/dev`

To see a failover, find the primary (`Leader`) and stop it:

```sh
docker exec labctl-postgres-ha-node1-1 chpst -u postgres patronictl -c /etc/patroni.yml list
docker stop labctl-postgres-ha-node1-1    # if node1 is the leader
docker start labctl-postgres-ha-node1-1   # comes back as a replica
```

A replica takes over within a few seconds, or about 20 if you use `docker kill`.
Open connections break, so your app has to connect again. labctl shows
`unhealthy` until all three nodes are back. The `e` key needs node1 to be running.

Wait for `ready` before you stop another node. Only a replica that has every
commit may take over; if there is none, the cluster waits for the old primary.

## Scylla cluster

`scylla-cluster` starts with three nodes, each in its own rack, so a keyspace
with replication factor 3 has a copy on every node. It can run next to the
single-node `scylla`.

Press `n` to choose 1 to 5 nodes. Before the first start this sets how many are
created. While the cluster runs, it adds nodes, or moves the data off nodes and
removes them. A node stays if the others cannot hold its data, for example when
going to two nodes with replication factor 3.

Programs on this machine connect through the first node, at `127.0.0.1:9043`.
It passes queries on, so every node is used. The nodes use the Docker
network `10.213.43.0/24`.

Drivers also try the other nodes, which cannot be reached from outside
Docker on a Mac. With three nodes that can delay connecting by 5 seconds in Python
and over 30 in Go, so tell the driver to use the first node only:

```go
cluster := gocql.NewCluster("127.0.0.1:9043")
cluster.DisableInitialHostLookup = true
```

```python
policy = WhiteListRoundRobinPolicy(["127.0.0.1"])  # from cassandra.policies
profile = ExecutionProfile(load_balancing_policy=policy)  # from cassandra.cluster
cluster = Cluster(["127.0.0.1"], port=9043, execution_profiles={EXEC_PROFILE_DEFAULT: profile})
```

## Redpanda

`redpanda` works with any Kafka client and takes less than half of Kafka's
memory. It starts three brokers, at `localhost:9092`, `localhost:9093` and
`localhost:9094`; giving a client one of them is enough. Containers on the
`labctl-redpanda_default` network use `node1:29092`.

It is not Kafka itself, so check what depends on Kafka's own tools or internals
against the real thing.

Press `n` to choose 1 to 5 brokers. New ones take the next ports. A cluster
cannot get smaller than the number of copies its topics keep. Once a consumer
group has been used on three brokers, three is the minimum until you reset it.

## Redis Sentinel

`redis-sentinel` runs one primary, two replicas and three sentinels, which make
a replica the primary if the primary stops. Give your client the sentinels and
the primary's name, `mymaster`; it finds the primary itself:

```go
rdb := redis.NewFailoverClient(&redis.FailoverOptions{ // github.com/redis/go-redis/v9
	MasterName:    "mymaster",
	SentinelAddrs: []string{"127.0.0.1:26379", "127.0.0.1:26380", "127.0.0.1:26381"},
})
```

The Redis nodes use the three ports after those, 26382 to 26384. To try a
failover, run `docker stop labctl-redis-sentinel-node1-1`. Writes work again
after about 6 seconds. `docker start` brings the node back as a replica. The
first time, node1 is the primary; the `e` key always opens the current one.

## Redis Cluster

`redis-cluster` runs three primaries, each with a replica. They form the cluster
at the first start.

```go
rdb := redis.NewClusterClient(&redis.ClusterOptions{ // github.com/redis/go-redis/v9
	Addrs:                      []string{"127.0.0.1:7001", "127.0.0.1:7002", "127.0.0.1:7003"},
	ClusterStateReloadInterval: time.Second,
})
```

To try a failover, run `docker stop labctl-redis-cluster-node1-1`. Its replica
takes over after about 9 seconds. The reload interval is for this: Docker keeps
the port of a stopped node open, so go-redis does not notice that it is gone, and
by default it takes up to a minute to look for the new primary.

In both services a stopped node makes the status `unhealthy` after about half a
minute, until the node is back.

All nodes call themselves 127.0.0.1, so that programs on this machine can reach
them. A program in a container has to share their network, for example with
`docker run --network container:labctl-redis-cluster-network-1`.

## Config

Optional, in `~/.config/labctl/config.yaml` (or under `$XDG_CONFIG_HOME`). Press
`E` to edit it in your `$VISUAL` or `$EDITOR`. When you close the editor, labctl
offers to restart the running services that you changed; they keep their data. An
editor with its own window has to wait until you close the file, such as
`EDITOR="code --wait"`.

```yaml
services:
  # Built-in services: change the host port or the image.
  postgres:
    port: 5440
    image: postgres:16-alpine
    memory: 512M                   # M or G; for each node of a cluster
    cpus: 1                        # whole cores; for each node of a cluster

  # How many nodes to create at the first start.
  scylla-cluster:
    nodes: 3

  # Your own compose files. Only file is required.
  search:
    file: ~/code/search/docker-compose.yml
    port: 9200                     # shown in the list
    url: http://localhost:{port}   # default: localhost:{port}
    shell:                         # what the e key opens
      service: es01                # a service in the compose file
      command: [bash]              # default: sh
```

- Your files run under a project named `labctl-<name>`, so their volumes are
  separate from ones you made by running the file yourself.
- Services without a healthcheck show `running` instead of `ready`, because
  labctl cannot tell when they accept connections.
- `memory` and `cpus` are limits: a service that needs more memory is stopped by
  Docker. Scylla and Redpanda set the memory aside for themselves instead; they
  use 1 core and 750M for each node by default, and 1G for the single `scylla`.
  For `grafana` they do not count for its Prometheus.
- Scylla cannot go back to fewer `cpus` while it has data. Raise it again, or
  reset the service.
- Relative paths start from the config file's folder.
- A database usually cannot open data from another major version. Reset the
  service after such a change. The built-in Postgres supports images up to 17;
  18 keeps its data elsewhere.

## Develop

```sh
make run     # start the app
make test    # run the tests
make integration  # start every service for real (needs Docker and free ports)
make check   # everything CI runs
make build   # build bin/labctl
```

## Git workflow

1. Pick an issue from the current milestone.
2. Branch from `main`, named for the work, such as `m3-daily-use`.
3. Run `make check` before pushing, and `make integration` if you changed the
   catalog or `internal/compose`.
4. Open a pull request with `Closes #<issue>` in its description.
5. Merge once both CI jobs pass: `check` (format, vet, unit tests, build) and
   `integration` (every service in real Docker).

The design is in [docs/superpowers/specs](docs/superpowers/specs/2026-12-19-labctl-design.md).

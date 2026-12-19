# labctl

A terminal app for running local dev infrastructure (Postgres, ScyllaDB, Kafka,
Redis) on Docker.

## Requirements

- Go (the version in `go.mod`; newer Go installs fetch it automatically)
- Docker with Compose v2

## Install

Download the file for your system from the repo's releases, unpack it, and put
`labctl` on your `PATH`. Or build it from a clone with `make build`, which
writes `bin/labctl`.

## Keys

| Key | Does |
|---|---|
| `s` | start or stop the selected service |
| `l` | follow its logs |
| `e` | open its shell: `psql`, `cqlsh`, `redis-cli`, or `bash` for Kafka |
| `c` | copy its connection URL |
| `R` | reset: delete its containers and data, after you confirm |
| `n` | change the number of nodes of `scylla-cluster` |
| `?` | list every key |
| `q` | quit; services keep running |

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

## Config

Optional, in `~/.config/labctl/config.yaml` (or under `$XDG_CONFIG_HOME`).
Restart labctl after changing it.

```yaml
services:
  # Built-in services: change the host port or the image.
  postgres:
    port: 5440
    image: postgres:16-alpine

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

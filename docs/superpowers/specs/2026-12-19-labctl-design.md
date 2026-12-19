# labctl design

## Intent

One terminal app to start, stop and check the databases and brokers used in
local development, all running in Docker.

lazydocker already handles generic containers. labctl earns its place by knowing
what each service is: when it is really ready, how to connect, which shell to open.

## Goals

- Built-in catalog: Postgres, ScyllaDB, Redpanda (for Kafka clients), Redis.
- "Ready" means the service accepts connections, not that its container is up.
- Copy the connection URL; open `psql`, `cqlsh` or `redis-cli` directly.
- Data survives stop and restart. Only Reset wipes it, after confirmation.
- Port conflicts are reported before starting, naming what holds the port.
- Users can add their own services as compose files.

## Non-goals for v0.1

Remote hosts, Kubernetes, multi-node clusters in the catalog, browsing data.

Since v0.1 Redpanda has replaced Kafka, because it takes less than half the
memory. The catalog also has a Scylla cluster of 1 to 5 nodes. Its volumes
record how many nodes it has, so labctl keeps no state of its own.

## Anti-goal

Locking services inside labctl. Everything must still work with plain
`docker compose` when labctl is not running.

## Approaches

1. **Drive `docker compose` (chosen).** Compose owns networks, volumes and
   health checks, and existing compose files work. Costs: a subprocess per
   action, and parsing its JSON output.
2. **Docker Engine SDK.** Finer control and event streams, but it means
   reimplementing much of Compose, and user compose files would not just work.

Compose does start, stop and reset. The SDK (`internal/engine`) supplies
read-only live data: change events, logs, memory and published ports.

Language: Go with Bubble Tea v2, following the earlier `tui-app` project.

## Screen

```
 labctl                              docker: running
 SERVICE        STATUS     PORT    MEM
 > postgres     ready      5432    84M
   scylla       starting   9042    1.1G
   redpanda     stopped    9092    -
   redis        stopped    6379    -
 ---------------------------------------------------
 postgres://dev:dev@localhost:5432/dev
 [s]tart/stop [l]ogs [c]opy URL [e]xec shell [R]eset
```

## Suggested structure

A proposal; change it as the code teaches you better.

| Package | Job |
|---|---|
| `cmd/labctl` | entry point |
| `internal/tui` | screens and keys; no direct Docker calls |
| `internal/catalog` | service definitions and embedded compose files |
| `internal/config` | reads `~/.config/labctl/config.yaml` and applies it to the catalog |
| `internal/compose` | runs `docker compose`, parses its output |
| `internal/engine` | live data from the Docker SDK |
| `internal/backend` | joins the two for the TUI, checks for port conflicts |

Rules worth keeping:

- Docker calls run inside a `tea.Cmd`, never in `Update`, so the UI never freezes.
- The TUI depends on a small interface, so it can be tested without Docker.
- Each service is its own compose project named `labctl-<service>`, so labctl
  never touches unrelated containers.
- Readiness comes from compose `healthcheck` entries. Without one a service is
  shown as running, never as ready.

## Errors to handle

Docker not running, a port in use, an image pull failing, a service that never
becomes healthy. Each appears in the UI with its cause; none exits the app.

## Milestones

1. **M1 Walking skeleton:** start and stop Postgres from the TUI.
2. **M2 Full catalog:** all four services with real readiness.
3. **M3 Daily use:** logs, shell, copy URL, reset, port conflicts, memory.
4. **M4 Your own services, v0.1:** custom compose files and a release.

Tasks live in GitHub issues.

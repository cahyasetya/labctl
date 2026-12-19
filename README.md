# labctl

A terminal app for running local dev infrastructure (Postgres, ScyllaDB, Kafka,
Redis) on Docker.

**Status:** early. It runs Postgres, ScyllaDB, Kafka and Redis; your own
services come next. Progress is
tracked in the repo's GitHub milestones.

## Requirements

- Go (the version in `go.mod`; newer Go installs fetch it automatically)
- Docker with Compose v2

## Keys

| Key | Does |
|---|---|
| `s` | start or stop the selected service |
| `l` | follow its logs |
| `e` | open its shell: `psql`, `cqlsh`, `redis-cli`, or `bash` for Kafka |
| `c` | copy its connection URL |
| `R` | reset: delete its containers and data, after you confirm |
| `q` | quit; services keep running |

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

# labctl

A terminal app for running local dev infrastructure (Postgres, ScyllaDB, Kafka,
Redis) on Docker.

**Status:** early. It can start and stop Postgres, ScyllaDB, Kafka and Redis;
logs, shells and more come next. Progress is
tracked in the repo's GitHub milestones.

## Requirements

- Go (the version in `go.mod`; newer Go installs fetch it automatically)
- Docker with Compose v2

## Develop

```sh
make run     # start the app
make test    # run the tests
make integration  # start every service for real (needs Docker and free ports)
make check   # everything CI runs
make build   # build bin/labctl
```

The design is in [docs/superpowers/specs](docs/superpowers/specs/2026-12-19-labctl-design.md).

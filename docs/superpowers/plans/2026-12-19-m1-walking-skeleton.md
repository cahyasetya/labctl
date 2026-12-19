# M1 Walking Skeleton Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Start and stop Postgres from the TUI, with live status (issues #1-#5).

**Architecture:** `catalog` embeds compose files, `compose` runs the docker CLI
and turns its output into a state, `tui` renders and sends actions through a
small `Client` interface.

**Tech Stack:** Go 1.26, Bubble Tea v2, Lip Gloss v2, Docker Compose v2.

**Spec:** `docs/superpowers/specs/2026-12-19-labctl-design.md`

## Global Constraints

- Docker calls run inside a `tea.Cmd`, never in `Update`.
- Each service is its own compose project named `labctl-<service>`.
- Readiness comes from compose `healthcheck` entries.
- Errors appear in the UI with their cause; none exits the app.
- Data survives stop and restart.

## Review Focus

1. Postgres is still initialising: shown as starting, never ready. The
   healthcheck uses TCP because the init-time server only listens on a socket.
2. Port 5432 is taken: the error is shown and the service reads stopped.
3. `s` pressed repeatedly while an action runs: only one action runs.
4. Docker stops or hangs while the app is open: calls time out, the header
   says so, and the app recovers by itself.
5. labctl is run from a folder with its own `.env`: it is ignored.

## Tasks

### Task 1: Catalog (#1)

**Files:** `internal/catalog/{catalog.go,postgres.yaml,catalog_test.go}`

**Produces:** `type Service struct { Name string; Port int; Compose []byte }`,
`func All() []Service`, `func (Service) Project() string`

- [x] Test: each entry has a pinned image, a healthcheck, its declared port, and a compose `name` equal to `Project()`
- [x] Implement; Postgres uses user, password and database `dev`, bound to 127.0.0.1:5432

### Task 2: Compose client (#2)

**Files:** `internal/compose/{compose.go,state.go,compose_test.go}`

**Produces:** `type State` (`Stopped`, `Starting`, `Ready`, `Unhealthy`, `Failed`);
`func New() *Client` with `Ping(ctx) error`, `Status(ctx, catalog.Service) (State, error)`,
`Up(ctx, catalog.Service) error`, `Down(ctx, catalog.Service) error`

- [x] Test: parse `ps` output as JSON lines, as an array and empty; table of container states to `State`; errors contain stderr; a hung command ends at its deadline
- [x] Implement; the compose file goes in on stdin; `Down` keeps volumes

### Task 3: TUI (#3, #4, #5)

**Files:** `internal/tui/{tui.go,tui_test.go}`, `cmd/labctl/main.go`

**Produces:** `func New(client Client, services []catalog.Service) Model`

- [x] Test with a fake client: cursor limits, toggle up and down, repeat presses ignored, failure shown, Docker down then recovered
- [x] Implement; refresh every 2 seconds

### Task 4: Prove it against Docker

- [x] Integration test behind the `integration` build tag: start, reach ready, write a row, stop, start, read the row back
- [x] Drive the real app in a terminal: start, ready, stop

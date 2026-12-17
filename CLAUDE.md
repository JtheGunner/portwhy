# portwhy — project instructions

Go CLI: `portwhy <port>` explains why a local port is taken (process, container, service) and stops the cause after confirmation. macOS and Linux only. Public repo `github.com/JtheGunner/portwhy`, MIT. Only deltas from the global rules are listed here.

## Scope guards

- Out of scope: Windows, Kubernetes port-forward detection, remote hosts, daemon/history/monitoring, TUI, firewall analysis, port scanning. Do not add them without the owner's say-so.
- All user-facing output is **English** (overrides the German/English option in `language.md`).
- Design and plan live in `docs/superpowers/` and are **local-only** (excluded via `.git/info/exclude`). Never `git add` them, never mention them in commits or PRs. Work is ticketed in YouTrack; each plan task is one ticket.

## Architecture

`socket` → `proc` → `detect` (docker, asking all Docker and Podman sockets → forwarding helper guard → systemd | launchd → devserver → generic) → `advise` → `report` → `render`; `kill` executes the `Terminator` a detector returns. OS-specific code only in `socket`, `proc`, `detect/systemd`, `detect/launchd`, `cli/deps_*.go` behind build tags and interfaces. Keep `cmd/portwhy/main.go` to startup and exit code.

## Hard rules

- Anything that shells out goes through `internal/execx.Runner` with a context timeout — no direct `exec.Command` elsewhere, so it stays fakeable.
- No cgo; one static binary. Runtime dependencies: cobra and `golang.org/x/term` only. Tests use stdlib `testing` — no assertion library. Ask before adding a dependency.
- Docker and Podman are spoken to via the Docker-compatible Unix-socket HTTP API (2 s timeout, silent skip when unreachable or not permitted), never via the `docker` or `podman` CLI.
- Killing safety is non-negotiable: always confirmed (prompt only on a TTY), never PID 1 or own PID, re-check process start time before signalling (PID reuse), verify the port is free afterwards, never escalate with silent `sudo`. A port held by a process we cannot see must never be reported as free.
- Exit codes: `0` busy and explained, `1` all free, `2` error, `3` kill failed, `130` interrupted by Ctrl-C; precedence `130 > 2 > 3 > 0 > 1`. JSON output carries `"version": 1`; changing the schema needs a version bump.
- Parsers for external formats (`/proc`, `lsof -F`, `pcblist_n`, `ps`, `launchctl`, Docker JSON) are untagged pure functions with fixtures in `testdata/`, so they run on both OSes.

## Testing

- `PORTWHY_TRACE=<file>` makes `--kill` append one line per stop and per port check to that file (time, way, duration, result). The e2e helper sets it for every portwhy run and prints the file when a test fails, so a flaky `--kill` run explains itself. Never set it in normal use.
- Text and JSON output are covered by golden files in `internal/render/testdata`; refresh with `go test ./internal/render -update` and review the diff by eye.
- End-to-end tests carry the `e2e` build tag: `go test -tags e2e ./e2e`. They run on ubuntu and macOS CI.
  - Docker tests are skipped without a reachable daemon and `docker` CLI (the tests may use the CLI for their own containers, portwhy never does). They build a `FROM scratch` image from `e2e/testdata/listener`, so nothing is pulled.
  - The systemd test starts a transient system unit with `sudo -n`. It runs only with `PORTWHY_E2E_SYSTEMD=1`; set that on disposable machines only.
  - On ubuntu CI both are mandatory (`PORTWHY_E2E_REQUIRE_DOCKER=1`, `PORTWHY_E2E_SYSTEMD=1`): a missing prerequisite fails the job. launchd has no end-to-end test.

## Commands

```bash
go build ./... && go vet ./...
golangci-lint run
go test ./...
go test -tags e2e ./e2e
go run ./cmd/portwhy 3000
```

## README drift check

CI job `drift` (pull requests only, warn-only) runs doc-drift-checker, pinned to a version in `ci.yaml`, with `.docdrift.yaml`. A `mappings` key is the full heading text including the emoji (or `#` plus the anchor, e.g. `#-flags`); a key that matches no heading is ignored silently, so verify with `doc-drift-checker links`. `🔢 Exit codes` is deliberately unmapped (`internal/cli/run.go` changes with almost every feature). A present `ignore` key replaces the built-in list, so the defaults are repeated there; keep them in sync when upgrading the tool. Moving to `--min-severity high` is a separate decision after a few weeks of warnings.

## Decisions on record

- macOS socket data comes from `lsof` (owning PID, own processes only without root) merged with the kernel list `net.inet.{tcp,udp}.pcblist_n` read through `syscall.Sysctl` (every listener, PID 0 for invisible owners); `netstat` is not used, `gopsutil` is not adopted. macOS 27 shows some callers (node, Go programs) only their own sockets: the collector then returns `socket.ErrRestricted`, and a port without a finding is never reported as free. `go test` runs the binary that way, so the full view can only be checked by hand from a shell. The layout is undocumented, so the parser rejects anything unexpected. Every `lsof` call runs with `-b -w`: an unreachable network mount otherwise blocks `lsof` until the command timeout. What `-b` leaves out stays in the kernel list with PID 0.
- macOS runs `ps`, `lsof`, `launchctl` and `brew` from fixed paths (`execx.Pinned`, `systemTools` in `cli/deps_darwin.go`); a missing tool is an error, never a `PATH` lookup. Under `sudo` the launchd detector acts for `SUDO_UID` (lists with `launchctl asuser`, unloads from `gui/<uid>`), and `brew services stop` runs with that user's uid and gid through `execx.NewRunnerAs`, because brew refuses root. A root login without `sudo` matches no launchd job; system daemons are not handled.
- A process that launchd started (parent PID 1) and that is stopped with a signal gets a restart hint (`launchd.WarnRestart`): a KeepAlive job comes back after about 4 s (default throttle 10 s), later than the 1 s verification, and portwhy never waits for it. Recognised jobs are unloaded with `launchctl bootout` and stay down.
- The systemd detector matches the whole cgroup of a unit, not only its MainPID: nginx-style workers also hold the port, and a signal to a worker is undone by the master respawning it, so only `systemctl stop` frees the port. The explanation shows the holder's role and a hint that the whole unit stops.
- Podman shares `internal/detect/docker`; `GET /version` decides the engine once a port matched, so Podman behind `docker.sock` is labelled Podman. Pods and Kubernetes are not handled.
- Dev-server heuristics are v0.2; `wait`/`free` subcommands only if demand appears.

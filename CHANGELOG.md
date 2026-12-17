# Changelog

All notable changes to this project are documented in this file.
The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.4.2] - 2026-12-17

### Changed
- macOS: a process that launchd started and that portwhy stops with a signal now carries a warning that a job with `KeepAlive` may start it again shortly after the stop. portwhy reports the port as free as soon as it is, so it cannot know about a later restart.

### Fixed
- macOS: `sudo portwhy` now explains and stops launchd jobs and Homebrew services of the user who ran `sudo`, as it does without `sudo`. Homebrew services are stopped with that user's rights, because `brew` refuses to run as root. A root login without `sudo` still sees no user jobs.

### Security
- macOS: `ps`, `lsof`, `launchctl` and `brew` are run from their fixed system locations instead of being searched on `PATH`. A missing tool is an error and never falls back to `PATH`.

## [0.4.1] - 2026-12-17

### Added
- `PORTWHY_TRACE=<file>` makes `--kill` append one line per stop and per port check (time, way, duration, result) to the file. It is meant for diagnosing a port that is reported as still busy after a stop; without the variable nothing is written.

### Fixed
- macOS: portwhy no longer fails with a timeout when a network mount (SMB, NFS) is unreachable. `lsof` is run with `-b -w`, so it skips the blocking calls instead of waiting for the mount.

## [0.4.0] - 2026-12-17

### Added
- Development servers are named with their framework (Vite, Next.js, Django, Rails, `artisan serve`, `http.server`), project folder and Git branch. JSON output gains the `details` entries `Framework`, `Project` and `Branch`. The JSON `title` stays the process name.
- The detail view shows the start time next to the uptime.
- More Docker sockets are found: the current Docker context, the rootless socket, Docker Desktop for Linux, every Colima profile and Rancher Desktop.
- Ports published by Podman containers are explained like Docker ports and stopped through Podman's API socket (rootless, rootful, `CONTAINER_HOST` and, on macOS, Podman Machine). `--source podman` filters for them.

### Changed
- For a Docker container, the facts about the local process that holds the port are labelled `Host process`, `Host command`, `Host user`, `Host directory` and `Host started by`.
- macOS: process details are collected once per run instead of per socket, so the overview of a busy machine takes well under a second instead of many seconds.
- `--dry-run` without `--kill` is an error.
- `--kill` asks once when one process, container or service holds several of the ports, names them in the prompt and reports each port on its own.
- `--kill` no longer asks for confirmation when stdout is redirected or piped, because the explanation is not on screen. Nothing is signalled and the exit code is `3`; `--yes` and `--dry-run` work as before.
- Known port forwarding helpers of Docker, Podman and their VMs get a warning and are no longer offered for stopping; `--kill` exits with code `3` for them.
- `--source docker` no longer includes Podman containers, also when Podman is reached through `docker.sock` or `DOCKER_HOST`.

### Fixed
- Docker, systemd and launchd explanations show the command line, user, working directory and parent chain, not only those of plain processes.
- `--kill` no longer reports a failure when several processes hold a port and stopping all of them frees it.
- Linux: every process that holds a socket is reported, not only the first one found, so an nginx master is no longer hidden behind one of its workers.
- When a master and its workers share a port, `--kill` stops the master first, and the detail view names it and shows its stop command.
- `--kill` no longer exits with code `3` when a single stop failed but the port ends up free.
- The overview and `--expanded` name the parent process of a shared port, not the one with the lowest PID.
- `--kill` no longer signals a service manager (such as `systemd --user`) that shares a socket with its service, and no longer stops that service when the manager would keep the port busy.
- Shell completion no longer suggests flags after `--`.
- macOS: a process that sets its own title is shown by its program name, for example `php-fpm` instead of `php-fpm.conf)`.
- With `--kill --force`, the explanation and the JSON `terminate.command` show the `kill -KILL` command that is run.
- A failed `--kill` names the port only once in its status line.
- A Docker socket that does not answer no longer hides the other sockets.
- Containers of every reachable daemon are found, not only those of the first one that answers.

## [0.3.2] - 2026-12-16

### Changed
- Shell completion suggests busy ports with their process names, and Tab on an empty word also lists the flags.

## [0.3.1] - 2026-12-16

### Added
- `--plain` prints one tab-separated line per socket (port, protocol, address, PID, source, name) for `grep` and `awk`. Combining it with `--json` is an error.
- A systemd explanation shows whether the port holder is the main process of the unit or a child, and hints that `systemctl stop` ends the whole unit.

### Changed
- macOS: portwhy reads the socket list from the kernel instead of `netstat`. Some callers, for example `npm` scripts, `node` and Go programs, only get to see their own sockets. portwhy then exits with code `2` for a port it cannot judge and marks listings as incomplete.
- Ctrl-C during `--kill` stops at once, also at a prompt, and exits with code `130`.
- `--force` without `--kill` is an error.
- The confirmation prompt appears when stdin and stderr are terminals.

### Fixed
- macOS 27: ports held by other users are no longer reported as free.
- macOS: long IPv6 addresses are shown in full and no longer produce a second, hidden holder.
- Processes are detected under non-English locales.
- A Docker container is matched by its bind address as well as its port.
- A port that `--source` hides is no longer reported as free.
- Process names with spaces are no longer cut off on macOS.
- `--kill` skips the remaining findings once a stop has freed the port.
- `--dry-run` reports protected and invisible targets correctly.

## [0.3.0] - 2026-11-12

### Added
- `--expanded` shows the overview of all ports in an airy layout: a titled rule per service, one row per port and a summary box.
- The `--kill` run prints a status line per port (`✓` stopped, `ℹ` left untouched, `⚠` failed) and closes with a `Result` box.
- Plain ASCII symbols and lines for `TERM=dumb` and non-UTF-8 locales.

### Changed
- The overview is a compact table with one row per service, a summary line and a hint line. Hidden owners appear as rows. The `Sources:` line is now part of the hint.
- The detail view uses a titled rule, one fact per row and status symbols for scope, stop command and advice. Long commands wrap over up to three lines instead of being cut off.
- Rules and boxes follow the terminal width, capped at 100 columns; piped output uses 78. `--wide` uses the full width.
- JSON output, exit codes, the confirmation prompt and the stop behaviour are unchanged.

## [0.2.0] - 2026-11-12

### Added
- `--source <name>` limits the port list to ports held by `docker`, `systemd`, `launchd` or `process` (a plain process without a service). The flag is repeatable and accepts comma-separated, case-insensitive values. It applies to text and JSON output, and `--kill` only stops what the filter shows. An unknown value is an error that lists the available sources.
- The all-ports list ends with a `Sources:` line that names the sources currently in use.
- Grouped overview: `portwhy` without arguments, and with ranges, groups busy sockets by the service or process that owns them. The ports of one owner share a line, workers of one service collapse into one row, hidden owners are summarised in one line, and `!` marks sockets reachable from the network.
- Compact detail view for named ports and every `--kill` run: the header names the service, labelled rows are aligned, short facts share one `Facts` row, and each distinct stop command is shown once.
- `--wide` keeps long lines intact on a terminal. Without it, long values are shortened to the terminal width; piped output is never shortened.
- Tab completion for the values of `--source`, including comma-separated lists.
- The Homebrew cask installs the bash, zsh and fish completions automatically.

### Changed
- The default text output is the grouped overview or the compact detail view described above. JSON output, exit codes and the stop behaviour are unchanged.
- Colour is also disabled for `TERM=dumb`; ports, titles and labels use bold and dim styles.
- Worker processes of a launchd job, for example `php-fpm` workers under `brew services`, are attributed to the job that started them and show the same title and stop command. Only the process itself or its direct parent counts as the job.
- Port arguments no longer trigger file name suggestions in the shell.

## [0.1.0] - 2026-11-12

First release.

### Added
- `portwhy [port|range]...` explains why a local port is taken: process, command line, user, uptime, working directory, parent chain, protocol and bind address. Without arguments it lists every listening port.
- Source detection with a source-appropriate way to stop it:
  - Docker containers, matched by published port through the Docker Unix-socket API (`docker stop` equivalent).
  - systemd services on Linux (`systemctl stop`, `--user` for user units).
  - launchd jobs on macOS (`launchctl bootout`) and Homebrew services (`brew services stop`).
  - Any other process (SIGTERM, then SIGKILL after confirmation).
- `-k`/`--kill` stops the cause after confirmation, `--yes` skips the prompt, `--force` sends SIGKILL at once, `--dry-run` only prints what would happen. Killing never targets PID 1 or portwhy itself, re-checks the process start time before signalling, verifies afterwards that the port is free and never escalates with a silent `sudo`.
- Advice for common situations: macOS AirPlay Receiver on ports 5000/7000, lingering `TIME_WAIT` sockets, listeners reachable from the network, and owners that are not visible without `sudo`.
- `--json` machine-readable output (schema `version` 1) and `--no-color`.
- Stable exit codes: `0` busy and explained, `1` all requested ports free, `2` error, `3` kill failed.
- Shell completion for bash, zsh and fish via `portwhy completion <shell>`.
- Pre-built binaries for macOS and Linux on amd64 and arm64, and a Homebrew tap (`JtheGunner/tap`).

[Unreleased]: https://github.com/JtheGunner/portwhy/compare/v0.4.2...HEAD
[0.4.2]: https://github.com/JtheGunner/portwhy/compare/v0.4.1...v0.4.2
[0.4.1]: https://github.com/JtheGunner/portwhy/compare/v0.4.0...v0.4.1
[0.4.0]: https://github.com/JtheGunner/portwhy/compare/v0.3.2...v0.4.0
[0.3.2]: https://github.com/JtheGunner/portwhy/compare/v0.3.1...v0.3.2
[0.3.1]: https://github.com/JtheGunner/portwhy/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/JtheGunner/portwhy/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/JtheGunner/portwhy/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/JtheGunner/portwhy/releases/tag/v0.1.0

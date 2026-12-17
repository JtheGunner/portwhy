<div align="center">

<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/logo/wordmark-dark.svg">
    <img src="assets/logo/wordmark-light.svg" alt="portwhy" width="360">
  </picture>
</h1>

**Why is this port taken — and can I free it?**
One command that explains who holds a port and stops it the right way.

<code>🔢 port</code> &nbsp;→&nbsp; <code>🧩 process · container · service</code> &nbsp;→&nbsp; <code>🛑 clean stop</code>

[![License](https://img.shields.io/badge/license-MIT-22c55e?style=flat-square)](LICENSE)
![Go](https://img.shields.io/badge/go-1.27%2B-3776ab?style=flat-square&logo=go&logoColor=white)
![Platforms](https://img.shields.io/badge/macOS%20·%20Linux-supported-0ea5e9?style=flat-square)
[![Release](https://img.shields.io/github/v/release/JtheGunner/portwhy?style=flat-square&color=8b5cf6)](https://github.com/JtheGunner/portwhy/releases)

</div>

---

## 🎯 What it is

When a server fails with `address already in use`, you normally combine `lsof` or `ss`, `docker ps`, `systemctl` and `ps` to find out who is responsible. `portwhy` answers it in one step: it follows the chain from the port to the process, its parents, and the container or service behind it — then offers to stop the cause, never silently.

```text
 port ──▶ process ──▶ parents ──▶ Docker │ Podman │ systemd │ launchd │ dev server │ plain process
                                              │
                          explanation + advice ──▶ [--kill] stop it, then verify the port is free
```

---

## 📦 Install

| | Method | Command |
| :-: | --- | --- |
| 🍺 | Homebrew (macOS) | `brew install JtheGunner/tap/portwhy` |
| 📥 | Binary (macOS, Linux) | Download the archive for your platform from [Releases](https://github.com/JtheGunner/portwhy/releases) and put `portwhy` on your `PATH` |
| 🐹 | From source | `go install github.com/JtheGunner/portwhy/cmd/portwhy@latest` |

portwhy is one static binary for macOS and Linux (amd64 and arm64).

> [!IMPORTANT]
> **Run portwhy directly from a shell on macOS.** Recent macOS versions (seen on 27.2) show some callers only their own sockets, for example `npm` scripts, `node` and Go programs. portwhy then never reports a port as free: a named port that it can see is explained and can be stopped, any other named port is `cannot tell`, and a listing is marked as incomplete. Both cases exit with code `2`.

---

## 🚀 Usage

```bash
portwhy                  # overview of every listening port, grouped by service
portwhy 3000-3010        # overview of a range
portwhy --source docker  # overview of the ports held by Docker containers only
portwhy 3000             # explain one port in detail
portwhy 3000 5432        # several ports in detail
portwhy 3000 --kill      # explain, then stop the cause after confirmation
```

Without arguments, and for ranges, portwhy prints a compact table: one row per service or process, with its ports, protocol, bind address and owner. Free ports are left out. `⚠` marks sockets reachable from the network, and a summary line counts busy ports, services and hidden owners.

```text
$ portwhy
     Service / process                    Ports                   Proto  Bind       Owner
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
  ⚠  Spotify                              1900, 5353              udp    0.0.0.0    PID 13250
     Antigravity                          3000, 3100, 3306, 3890  tcp    127.0.0.1  PID 3983
  ⚠  Docker container "db" (postgres:16)  5432                    tcp    0.0.0.0    postgres (PID 812)
     Homebrew service "php@8.4"           9000                    tcp    127.0.0.1  php-fpm (PID 3884) +2 more
  ⚠  Owner not visible                    22, 88, 137, 138, 445   tcp    0.0.0.0    run with sudo
──────────────────────────────────────────────────────────────────────────────────────────────────────────────
  13 busy ports · 4 services · ⚠ 8 reachable from the network · 5 ports with hidden owner
  ℹ  Details: portwhy 1900    Airy view: --expanded    Filter: --source docker|launchd|process
```

Add `--expanded` for an airier layout with a titled rule per service, one row per port and a summary box. It suits a short list better than a busy machine.

```text
$ portwhy --expanded
──────────────────────────────────────── Spotify · 2 ports ─────────────────────────────────────────

  ⚠  1900  udp  0.0.0.0    PID 13250
  ⚠  5353  udp  0.0.0.0    PID 13250
```

The hint under the all-ports overview names the sources currently in use, so you can see what to filter by. `--source` accepts `docker`, `podman`, `systemd`, `launchd` and `process` (a plain process without a service). `docker` does not include Podman containers. Repeat the flag or separate values with commas to combine them. With `--kill`, the filter also limits which ports are stopped.

The filter never turns a busy port into a free one. If you name a port that only other sources hold, portwhy says so, stops nothing on it and exits with `0` (unless another stop fails):

```text
$ portwhy 3000 --source docker
:3000 is busy, but not held by docker.
```

If no port matches at all, but a range holds busy ports of other sources, portwhy also prints `No busy ports from docker; busy ports held by other sources are hidden.` With `--json` and `--plain`, these notes go to stderr, and stdout does not list the hidden ports. Empty output therefore does not mean that a port is free; check the exit code.

Without `sudo`, the owner of some ports is not visible. portwhy then counts such a port as `process`, so `--source systemd` or `--source launchd` can report it as not held by that source although a unit or job holds it. Run with `sudo` to filter reliably.

A named port gets a detailed block that names the service, lists its facts and shows how it would be stopped. A free port says so:

```text
$ portwhy 9000 3000
───────────────────── :9000 · Homebrew service "php@8.4" ─────────────────────

  ℹ  tcp 0.0.0.0

     Process     php-fpm (PID 3884) +2 more
     User        jeffry
     Uptime      3d 0h (since 2026-11-09 08:30)
     Started by  php-fpm ← launchd
     Label       homebrew.mxcl.php@8.4
     Command     /opt/homebrew/opt/php/sbin/php-fpm --nodaemonize
     Directory   /opt/homebrew/var

  →  Stop        brew services stop php@8.4

  ⚠  Reachable from the network (bound to all interfaces).

─────────────────────────────────── :3000 ────────────────────────────────────

  ✓  free
```

Whatever the source, the block shows the command line, user, working directory and parent chain (`Started by`) of the process, as far as they are readable, and the uptime with the start time in local time. For a Docker container, `Uptime` belongs to the container. The labels starting with `Host` (`Host process`, `Host command` and so on) describe the local process that holds the port and forwards it, for example `docker-proxy` or a VM helper, not a process inside the container.

Several processes of one service on the same port (a master and its workers) share one block. It is named after the parent process, and its stop command targets that one. A child with another name gets its own block below, without a stop command. When a service manager such as `systemd` holds the socket too (socket activation), `portwhy` does not signal it and says so instead. On a terminal, lines fit the terminal width, capped at 100 columns, and a long command wraps over at most three lines. Piped output uses 78 columns and is never shortened. Use `--wide` to use the full terminal width and keep long values intact. Terminals without Unicode support (`TERM=dumb` or a non-UTF-8 locale) get plain ASCII symbols and lines.

With `--kill`, a process, container or service that holds several of the ports is confirmed and stopped only once, and the prompt names those ports. Every port gets a status line (`✓` stopped, `ℹ` left untouched, `⚠` failed) on stderr, followed by a `Result` box.

> [!TIP]
> Add `--dry-run` to `--kill` to see exactly what would be executed without stopping anything.

### 🐳 Docker and Podman

A published container port is explained with the container's name, image, mapping, uptime and restart policy. `--kill` stops the container through the engine's API on its Unix socket; no `docker` or `podman` CLI is run. Podman pods and Kubernetes are not handled.

portwhy asks all of these sockets at once, as far as they exist. If two daemons publish the same port, the first in this order counts:

| | Engine | Sockets |
| :-: | --- | --- |
| 🐳 | Docker | `$DOCKER_HOST` (`unix://` only), the current Docker context, `/var/run/docker.sock`, the rootless socket, then those of Docker Desktop, Colima, OrbStack and Rancher Desktop |
| 🦭 | Podman | `$CONTAINER_HOST` (`unix://` only) |
| 👤 | Podman, rootless | `$XDG_RUNTIME_DIR/podman/podman.sock`, `/run/user/<uid>/podman/podman.sock` |
| 🔐 | Podman, rootful | `/run/podman/podman.sock` |
| 🍎 | Podman Machine (macOS) | `$TMPDIR/podman/podman-machine-default-api.sock`, `~/.local/share/containers/podman/machine/podman.sock` |

Podman needs an active API socket. On Linux, enable it with `systemctl --user enable --now podman.socket` (rootless) or `sudo systemctl enable --now podman.socket` (rootful). On macOS, the machine has to be running; for a machine with another name, set `CONTAINER_HOST` to its socket.

> [!NOTE]
> A socket that you may not read is skipped without a message. The port is then explained like any other process, never reported as free. Rootful Podman needs `sudo portwhy`. With `sudo`, portwhy searches the sockets of `root`, so it may not see your rootless containers.

A container that a systemd unit runs gets a hint naming the unit, because the unit may start it again.

### 📄 Plain output

`--plain` prints one line per listening socket and process holding it, without grouping, colour or shortening, for `grep`, `awk` and `cut`. Columns are separated by a tab, in this fixed order:

| # | Column | Example |
| :-: | --- | --- |
| 1 | port | `5432` |
| 2 | protocol (`tcp` or `udp`) | `tcp` |
| 3 | address | `0.0.0.0` |
| 4 | PID (`0` if the owner is not visible) | `812` |
| 5 | source that explained the socket (`docker`, `podman`, `systemd`, `launchd`, `process`) | `docker` |
| 6 | process name (`-` if the owner is not visible) | `postgres` |

Lines are ordered by port, protocol, address and PID. A socket with a hidden owner gets its own line. A port with no listener prints nothing, and neither does a port that `--source` hides. Exit codes are unchanged, and `--plain` cannot be combined with `--json` (exit code 2).

```bash
portwhy --plain | awk -F'\t' '$5 == "docker" { print $1 }'
```

---

## 🧭 Development servers

A plain process that is a known development server is named after its framework and project, for example `Vite "shop"`. The detailed view also shows the project folder and the Git branch. It is stopped with a signal like any other process, and its source stays `process`.

| | Framework | Recognised command |
| :-: | --- | --- |
| ⚡ | Vite | the `vite` script or binary |
| ▲ | Next.js | `next dev`, `next start`, `next-server` |
| 🎸 | Django | `manage.py runserver`, `django-admin runserver` |
| 💎 | Rails | `rails server`, `rails s`, and `puma` in a Rails application folder |
| 🐘 | Laravel | `artisan serve` and the PHP server it starts |
| 🐍 | http.server | `python -m http.server` |

The project folder is the nearest folder at or above the working directory that holds a Git repository (the home folder does not count), otherwise the working directory itself. The branch is read from the repository files; a detached HEAD shows the short commit hash. portwhy never runs `git` or anything from the project.

Anything else stays a plain process, including on macOS a script whose path contains spaces. A project folder or branch that cannot be read is left out.

---

## 🚩 Flags

| | Flag | Effect |
| :-: | --- | --- |
| 🛑 | `-k`, `--kill` | stop the cause of a busy port after confirmation |
| ✅ | `-y`, `--yes` | skip the confirmation prompt (requires `--kill`) |
| 💥 | `--force` | send SIGKILL immediately instead of SIGTERM (requires `--kill`); containers and services are stopped as usual |
| 👀 | `--dry-run` | show what `--kill` would do without doing it (requires `--kill`) |
| 🔎 | `--source <name>` | only show ports held by this source: `docker`, `podman`, `systemd`, `launchd` or `process` (repeatable, comma-separated) |
| 🤖 | `--json` | print machine-readable JSON (`"version": 1`) |
| 📄 | `--plain` | print one tab-separated line per socket: port, protocol, address, PID, source, name (cannot be combined with `--json`) |
| 🎨 | `--no-color` | disable coloured output (`NO_COLOR`, `TERM=dumb` and non-TTY output are honoured too) |
| 🪟 | `--expanded` | show the overview of all ports in the airy layout, one row per port |
| ↔️ | `--wide` | use the full terminal width and keep long values intact |
| 🏷️ | `-v`, `--version` | print the version |

---

## 🔢 Exit codes

| Code | Meaning |
| :-: | --- |
| `0` | at least one busy port was explained and nothing failed |
| `1` | all requested ports are free (without port arguments: no busy port to list) |
| `2` | error (invalid input, unreadable data, unsupported OS), or macOS hides sockets so that the answer is incomplete |
| `3` | a kill failed |
| `130` | `--kill` was interrupted with Ctrl-C |

When several apply, the precedence is `130` > `2` > `3` > `0` > `1`.

After Ctrl-C during `--kill`, portwhy prints `portwhy: interrupted; no further signals sent` on stderr. Ports finished before keep their status lines and the `Result` box.

With port arguments (single ports or ranges), `0` and `1` follow the real occupancy, also with `--source`: a port that another source holds is busy, so the exit code is `0`. The exception is a run without port arguments: `portwhy --source docker` exits with `1` and prints `No busy ports from docker.` when no port of that source is busy, even if other ports are.

---

## 🛡️ Stopping safely

> [!IMPORTANT]
> Stopping is always an explicit, confirmed action. The prompt appears only when stdin, stdout and stderr are terminals. If stdout is redirected or piped, the explanation is not on screen, so portwhy does not ask: it signals nothing and exits with code `3`. Run it without redirection or use `--yes`.

- Each source is stopped the way it expects: `docker stop`, `podman stop`, `systemctl stop`, `launchctl bootout`, `brew services stop`, or a signal for a plain process.
- When several processes hold a port, `--kill` stops a parent before the processes it started and skips the rest once the port is free. The result counts for the port as a whole: if it ends up free, a single failed stop is shown but is not a failure.
- portwhy never stops PID 1 or itself, re-checks the process start time before signalling (PID reuse), and verifies afterwards that the port is free.
- A process owned by another user is reported with a `sudo` hint. portwhy never escalates silently.
- A port held by a process that portwhy cannot see is never reported as free.
- Known port forwarding helpers of a container runtime or its VM (Docker Desktop, `docker-proxy`, OrbStack, Lima, Colima, Rancher Desktop, rootless Docker and Podman, `conmon`, Podman Machine) are never stopped, because that can take down the whole environment. portwhy explains them with a warning, and `--kill` exits with code `3`. A port that a reachable daemon reports as published is stopped with `docker stop` or `podman stop` as usual.
- Which container sockets are asked is listed under [Docker and Podman](#-docker-and-podman).
- Ctrl-C ends `--kill` immediately, also at a prompt: nothing more is asked or signalled. A signal already sent is not undone.
- Hints warn when the cause will come back, for example a Docker restart policy or a systemd `Restart=` setting. A systemd explanation says whether the port holder is the main process of the unit and warns that `systemctl stop` ends the whole unit.

---

## ⌨️ Shell completion

Tab completes flags, busy ports and the values of `--source` (`portwhy --source d<Tab>` → `docker`).

- `portwhy <Tab>` lists the listening TCP ports below 32768, each with its process name, followed by the flags.
- After a digit (`portwhy 5<Tab>`), every matching port is listed, including UDP ports and ports from 32768 on.
- Ports and flags that are already on the command line are left out.

Ports of other users' processes can appear without a name. On recent macOS versions, shells that Apple does not ship (for example bash or fish from Homebrew) may not list those ports at all.

With Homebrew the completions for bash, zsh and fish are installed automatically. Restart your shell to pick them up. For a manual install, load the script once:

| | Shell | Enable for the current session | Enable permanently |
| :-: | --- | --- | --- |
| 🐚 | bash | `source <(portwhy completion bash)` | `portwhy completion bash > ~/.local/share/bash-completion/completions/portwhy` |
| 🌀 | zsh | `source <(portwhy completion zsh)` | `portwhy completion zsh > "${fpath[1]}/_portwhy"` |
| 🐟 | fish | `portwhy completion fish \| source` | `portwhy completion fish > ~/.config/fish/completions/portwhy.fish` |

> [!NOTE]
> bash needs the `bash-completion` package, and zsh needs `compinit` enabled in `~/.zshrc`.

Run `portwhy completion <shell> --help` for more details on each shell.

---

## 🛠️ Development

Requires Go 1.27 or newer.

```bash
go build ./...
go vet ./...
golangci-lint run
go test ./...
go test -tags e2e ./e2e   # end-to-end tests against real listeners and, if Docker runs, containers
go run ./cmd/portwhy --version
```

Pull requests are also checked by [doc-drift-checker](https://github.com/JtheGunner/doc-drift-checker), which warns when code linked to a README section changed but the section did not. The links live in [`.docdrift.yaml`](.docdrift.yaml); the check only warns and never fails the build.

---

## 📝 Changelog

See [CHANGELOG.md](./CHANGELOG.md).

---

## 🤝 Contributing

Issues and pull requests are welcome. Please open an issue first for larger changes, and run `go vet ./...`, `golangci-lint run` and `go test ./...` before submitting.

---

## 📄 License

MIT — see [LICENSE](./LICENSE)

---

<div align="center"><sub>Made for developers who just want their port back.</sub></div>

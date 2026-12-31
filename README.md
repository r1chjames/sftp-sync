# sftpsync

<img src="docs/brand/logo.svg" alt="sftpsync" width="260">

**Your photos, synced home.** A local-first SFTP photo sync daemon that pulls new
shots from cameras, phones, and NAS onto your own disk — atomically, sorted by
EXIF capture date, with no cloud account or open ports.

sftpsync is a lightweight Go daemon that watches your SFTP sources and pulls new
photos down to a local folder you control. Every file lands atomically, is
verified against what the server is offering, and can be organised by EXIF
capture date with RAW and JPEG kept together. Run it from the CLI, a macOS
menu-bar app, or a local-only Web UI — no cloud account, no port forwarding, no
telemetry.

[![CI](https://github.com/r1chjames/sftp-sync/actions/workflows/ci.yml/badge.svg)](https://github.com/r1chjames/sftp-sync/actions/workflows/ci.yml)
[![Latest release](https://img.shields.io/github/v/release/r1chjames/sftp-sync)](https://github.com/r1chjames/sftp-sync/releases)
[![Go version](https://img.shields.io/github/go-mod/go-version/r1chjames/sftp-sync)](go.mod)
![Platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Linux-2b3137)

**Landing page:** [r1chjames.github.io/sftp-sync](https://r1chjames.github.io/sftp-sync/) ·
**User guides:** [docs/guides/README.md](docs/guides/README.md) ·
**Releases:** [GitHub releases](https://github.com/r1chjames/sftp-sync/releases) ·
**Security:** [SECURITY.md](SECURITY.md) ·
**Contributing:** [CONTRIBUTING.md](CONTRIBUTING.md)

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/webui-dashboard-dark.png">
  <img src="docs/assets/webui-dashboard.png" alt="sftpsync local Web UI dashboard showing job status, file and byte progress">
</picture>

## Quickstart

Install on macOS or Linux in one command:

```bash
curl -fsSL https://raw.githubusercontent.com/r1chjames/sftp-sync/main/install.sh | bash
```

The script downloads the release for your OS and architecture, verifies its
SHA-256 checksum, installs `sftpsync` and `sftpsyncd` to `/usr/local/bin`,
registers a LaunchAgent on macOS (plus `sftpsyncbar.app` in `/Applications`), and
writes a systemd user unit on Linux.

Create a job and check it:

```bash
sftpsync init            # interactive config, dry-run test, optional add
# or run the local Web UI wizard:
sftpsync ui
sftpsync status
```

Pass install options after `-s --`:

```bash
# Install into a directory you own instead of /usr/local/bin
curl -fsSL https://raw.githubusercontent.com/r1chjames/sftp-sync/main/install.sh | bash -s -- --prefix ~/.local/bin

# Skip the macOS menu-bar app
curl -fsSL https://raw.githubusercontent.com/r1chjames/sftp-sync/main/install.sh | bash -s -- --no-gui

# Skip the LaunchAgent / systemd user unit; run sftpsyncd yourself
curl -fsSL https://raw.githubusercontent.com/r1chjames/sftp-sync/main/install.sh | bash -s -- --no-service
```

See the [quick start guide](docs/guides/quickstart.md) for all options and a
first job walkthrough.

**Build from source** (Go version from [`go.mod`](go.mod)):

```bash
git clone https://github.com/r1chjames/sftp-sync
cd sftp-sync
go build -o sftpsyncd ./cmd/sftpsyncd
go build -o sftpsync  ./cmd/sftpsync
```

On Linux the desktop tray companion (`sftpsynctray`) is built from source and
needs cgo with GTK 3 and Ayatana AppIndicator headers — see
[CONTRIBUTING.md](CONTRIBUTING.md) and the
[quick start guide](docs/guides/quickstart.md#linux-tray-companion).

Homebrew packaging is tracked in
[issue #35](https://github.com/r1chjames/sftp-sync/issues/35) and is not
published yet (the tap repository does not exist), so no Homebrew formula is
available today. Use `install.sh` or build from source.

## Features

| Area | What you get |
| --- | --- |
| Core sync | Multiple independent jobs, each with its own SFTP source and poll interval; bounded download workers; on-demand sync; durable pause and resume across daemon restarts; graceful shutdown. |
| Safety and verification | Temp-file + atomic rename writes; local manifest tracking mtime and size; optional `verify: sha256` content hashing; retries with exponential backoff and jitter; free-space check before each batch; host-key verification against `~/.ssh/known_hosts`; stale staging-file cleanup; partial scans reported as failures. |
| Photo organisation | EXIF `DateTimeOriginal` folders (`year`, `year_month`, `year_month_day`) with fallback to the remote path; RAW+JPEG, Live Photo, and sidecar grouping; collision policies (`rename`, `skip`, `error`); extension filters. |
| Scheduling and filters | Per-job interval; include/exclude glob rules (`*`, `**`, `?`, `[...]`); inclusive `since`/`until` mtime date ranges; bandwidth cap (`max_bytes_per_sec`); quiet hours with timezone. |
| Interfaces and operations | CLI (`sftpsync`); macOS menu-bar app (`sftpsyncbar`); Linux tray companion (`sftpsynctray`); local-only Web UI (`sftpsync ui`); interactive setup (`sftpsync init`); `validate`, dry-run `test`, `doctor`, `history`, `logs`, `reload`, `upgrade`, and `uninstall`. |

## Visual tour

**CLI** — install, job setup, status, and controls:

![sftpsync CLI demo showing install, init, status, pause and resume](docs/assets/cli-demo.svg)

**Web UI wizard** — create a job without hand-editing YAML:

![sftpsync Web UI job wizard](docs/assets/webui-wizard.png)

**Diagnostics** — health checks for daemon, socket, configs, and environment:

![sftpsync Web UI diagnostics view](docs/assets/webui-diagnostics.png)

**Architecture** — one daemon, one CLI, shared internal packages, and optional tray and Web UI clients:

![sftpsync architecture diagram](docs/assets/architecture.svg)

## Security at a glance

- **Unix socket only (`0600`).** The daemon does not listen on TCP; clients talk
  to `~/.local/share/sftpsync/daemon.sock`.
- **Loopback-only Web UI.** `sftpsync ui` binds to `127.0.0.1`, opened by a
  single-use token for that process, with a session cookie and CSRF token on
  state-changing requests.
- **Host-key verification.** Servers are checked against `~/.ssh/known_hosts` by
  default; disabling it is explicit and not recommended.
- **Secret references, not plaintext.** Passwords and passphrases can come from
  files, the OS keychain, `${ENV_VAR}`, or ssh-agent.
- **Atomic writes.** Downloads land in a temp file and are renamed into place;
  partial files are never committed.
- **Local-first.** No telemetry, no cloud account, no external assets; the only
  outbound connection is to the SFTP server you configure.

Report vulnerabilities privately through
[GitHub Security Advisories](https://github.com/r1chjames/sftp-sync/security/advisories/new);
see [SECURITY.md](SECURITY.md).

## Configuration and data

Copy the annotated example and edit it:

```bash
cp config.yaml.example config.yaml
```

```yaml
sftp:
  host: photos.example.com
  port: 22
  user: myuser
  key_path: ~/.ssh/id_rsa     # or password_file / password_keychain / ssh-agent
  remote_path: /photos

local_path: ~/Pictures/sftp-sync

sync:
  interval: 60s
  workers: 4
  folder_structure: year_month   # none | year | year_month | year_month_day
  collision_policy: rename       # rename | skip | error
  verify: size                   # size | sha256
  group_sidecars: true
```

Submit it with `sftpsync add /path/to/config.yaml`, or create jobs interactively
with `sftpsync init` or the Web UI wizard.

Everyday commands:

```bash
sftpsync list
sftpsync status [<id>]
sftpsync sync <id>       # scan and download now
sftpsync pause <id>
sftpsync resume <id>
sftpsync reload <id>     # apply config changes in place
sftpsync doctor          # check daemon, socket, configs, environment
sftpsync remove <id>
sftpsync stop            # shut down the daemon
```

Runtime state lives under `~/.local/share/sftpsync/`:

| Path | Contents |
| --- | --- |
| `registry.json` | Persisted list of jobs, including paused state |
| `jobs/<id>.json` | Per-job sync manifest |
| `daemon.sock` | Unix socket (present only while the daemon is running) |
| `sftpsyncd.log` | Daemon log for the LaunchAgent/systemd unit and tray apps |

## Documentation

| Document | What it covers |
| --- | --- |
| [User guides index](docs/guides/README.md) | Entry point for all guides and platform notes |
| [Quick start](docs/guides/quickstart.md) | Install, options, first job, Web UI, upgrade, uninstall, tray companions |
| [Job recipes](docs/guides/recipes.md) | Copy-paste configs for NAS, home server, phone sources, filters, bandwidth, quiet hours, reloads |
| [SSH and credentials](docs/guides/ssh-and-credentials.md) | Keys, `~/.ssh/config`, `known_hosts`, ssh-agent, secret files and keychain |
| [Photos and verification](docs/guides/photos-and-verification.md) | EXIF folders, sidecar grouping, collision policies, verification modes |
| [Services and logging](docs/guides/services-and-logging.md) | macOS LaunchAgent, Linux systemd user unit, logs, notifications, diagnostics |
| [Troubleshooting](docs/guides/troubleshooting.md) | Symptom-to-fix table, FAQ, `doctor`, `validate`, `test`, bug-report checklist |
| [`config.yaml.example`](config.yaml.example) | Annotated reference for every config key |
| [Brand identity](docs/brand.md) | Positioning, voice, palette, logo usage, copy deck |
| [Web UI design](docs/web-ui-design.md) | Local Web UI layout, flows, and security model |
| [`CLAUDE.md`](CLAUDE.md) | Architecture and contributor context for the codebase |

## Status and roadmap

sftpsync is preparing for the **v0.2.0** launch.

- **macOS:** `sftpsyncd`, `sftpsync`, and the `sftpsyncbar` menu-bar app
  (installed by `install.sh` with a LaunchAgent), plus the local Web UI.
  Code signing and notarization are deferred pending Apple Developer ID
  credentials ([issue #36](https://github.com/r1chjames/sftp-sync/issues/36)).
- **Linux:** `sftpsyncd`, `sftpsync`, a systemd user unit via `install.sh`, the
  local Web UI, and the `sftpsynctray` desktop tray companion built from source.
- **Homebrew:** packaging is held pending tap repository creation
  ([issue #35](https://github.com/r1chjames/sftp-sync/issues/35)).
- **Windows:** intentionally skipped for now.

Active and planned work is tracked in
[`docs/github-issues-roadmap.md`](docs/github-issues-roadmap.md) and on GitHub.

## Contributing

Contributions are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md) for
prerequisites, repository layout, checks, and PR expectations, and open an
[issue](https://github.com/r1chjames/sftp-sync/issues) to discuss larger changes.

## License

A `LICENSE` file is pending selection by the project owner. Until one is added,
no license is granted and the repository is not offered under an open-source
license.

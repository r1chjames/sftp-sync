# sftpsync — Claude context

## What this project is

A Go daemon (`sftpsyncd`) that manages multiple independent SFTP sync jobs. A CLI client (`sftpsync`) submits and controls jobs over a Unix socket, and a macOS menu-bar app (`sftpsyncbar`) shows live status and controls the daemon. Each job polls an SFTP server on its own interval and downloads new/changed files to a local directory.

## Architecture

Three binaries, one shared internal package tree:

- `cmd/sftpsyncd` — long-running daemon process
- `cmd/sftpsync` — CLI client; communicates with the daemon via HTTP over a Unix socket
- `cmd/sftpsyncbar` — macOS menu-bar app; `darwin` build tag + cgo via `github.com/getlantern/systray`, so it builds on macOS only. Its presentation/polling logic lives in `internal/menubar`, which is pure Go and tested on Linux too.

Internal packages:
- `internal/apiclient` — HTTP-over-Unix-socket client shared by the CLI and menu bar
- `internal/config` — YAML config loading and validation
- `internal/daemon` — job registry, lifecycle, HTTP API server
- `internal/exif` — EXIF `DateTimeOriginal` extraction for folder organisation
- `internal/humanize` — byte, percentage, and phase formatting shared by CLI and menu bar
- `internal/menubar` — cross-platform menu-bar presentation and adaptive polling logic (no systray/cgo)
- `internal/sftp` — SSH/SFTP client (connect, walk, atomic download)
- `internal/state` — per-job JSON manifest (mtime+size, optional SHA-256 digest and destination path)
- `internal/syncer` — polling loop, diff logic, bounded download worker pool, folder layout/collision handling, stale staging cleanup, retries/backoff, verification/adoption, free-space check
- `internal/verify` — streaming SHA-256 hashing with cancellation

## Key design decisions

- **Unix socket** at `~/.local/share/sftpsync/daemon.sock`, `chmod 600`. HTTP protocol over the socket so standard `net/http` works on both sides with a custom `DialContext`.
- **Each job gets its own manifest** at `~/.local/share/sftpsync/jobs/<id>.json`. The daemon always overrides `config.StatePath` — the value in the config file is ignored when running via the daemon.
- **Job IDs** are 8-char random hex strings (`crypto/rand`).
- **Registry** at `~/.local/share/sftpsync/registry.json` is the source of truth for persisted jobs, including paused state. Daemon restores all registry jobs on startup.
- **Pause/resume is durable**: changing paused state saves the registry; if the save fails, the runtime state is rolled back and the request fails.
- **Shutdown is unified** through `Daemon.Shutdown()` → `d.cancel()`. This cancels all syncer contexts and triggers `srv.Shutdown` via a goroutine watching `d.ctx.Done()`. Both SIGINT/SIGTERM and `POST /shutdown` funnel through this path.
- **Go 1.22 ServeMux** — uses method+path routing (`GET /jobs/{id}`) and `r.PathValue("id")`.
- **Atomic writes everywhere** — both file downloads and manifest/registry saves use temp-file + `os.Rename`.
- **Menu-bar logic is pure**: `internal/menubar` has no systray/cgo dependency and is tested on Linux, while `./cmd/sftpsyncbar` builds in the macOS CI job.

## API endpoints

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/jobs` | List all jobs |
| `POST` | `/jobs` | Add a job (`{"config_path": "/abs/path"}`) |
| `GET` | `/jobs/{id}` | Get one job with status |
| `DELETE` | `/jobs/{id}` | Stop and remove a job |
| `POST` | `/jobs/{id}/sync` | Trigger an immediate scan and download (`202 Accepted`, job status) |
| `POST` | `/jobs/{id}/pause` | Pause the job; stops starting new work, persisted in registry (`202 Accepted`) |
| `POST` | `/jobs/{id}/resume` | Clear paused state and scan immediately, persisted in registry (`202 Accepted`) |
| `POST` | `/shutdown` | Graceful daemon shutdown |

Control endpoints return `404 Not Found` for an unknown job; pause and resume are idempotent and roll back runtime state if the registry write fails.

## Building and running

```bash
go build -o sftpsyncd ./cmd/sftpsyncd
go build -o sftpsync  ./cmd/sftpsync
CGO_ENABLED=1 go build -o sftpsyncbar ./cmd/sftpsyncbar  # macOS only (darwin + cgo)
./sftpsyncd                          # start daemon
./sftpsync add /path/to/config.yaml  # submit a job
./sftpsync list
```

Run tests with `go test ./...`; `go test ./internal/menubar/` also runs on Linux, while building `./cmd/sftpsyncbar` happens in the macOS CI job.

## Dependencies

- `github.com/getlantern/systray` — macOS menu-bar tray bindings (cgo, darwin only)
- `github.com/pkg/sftp` — SFTP client
- `github.com/rwcarlsen/goexif` — EXIF capture-date metadata
- `golang.org/x/crypto` — SSH transport, known_hosts, ssh-agent
- `gopkg.in/yaml.v3` — config parsing

No web framework, no CLI framework — stdlib only beyond these dependencies.

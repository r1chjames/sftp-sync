# Contributing to sftpsync

Thanks for helping improve sftpsync. This document covers prerequisites, the
repository layout, checks to run before opening a PR, and what a good PR looks
like. For architecture details, see [CLAUDE.md](CLAUDE.md).

## Prerequisites

- **Go:** the version declared in [`go.mod`](go.mod).
- **macOS menu-bar app (`cmd/sftpsyncbar`):** macOS only, needs Xcode Command
  Line Tools (`xcode-select --install`) for cgo and the `getlantern/systray`
  bindings.
- **Linux tray app (`cmd/sftpsynctray`):** needs cgo and the GTK 3 and Ayatana
  AppIndicator development headers:

  ```bash
  sudo apt-get install libgtk-3-dev libayatana-appindicator3-dev
  ```

- **Core daemon and CLI:** pure Go, no cgo required.

## Repository layout

```
cmd/
  sftpsyncd/       daemon binary
  sftpsync/        CLI client
  sftpsyncbar/     macOS menu-bar app (darwin + cgo)
  sftpsynctray/    Linux tray companion (cgo, GTK/AppIndicator)
internal/
  apiclient/       HTTP-over-Unix-socket client
  config/          YAML config loading and validation
  daemon/          job registry, lifecycle, HTTP API
  doctor/          health checks
  exif/            EXIF DateTimeOriginal extraction
  humanize/        byte, percentage, and phase formatting
  logfile/         daemon log file handling
  menubar/         cross-platform menu/tray presentation and polling logic
  notify/          desktop notifications
  secrets/         secret references (file, keychain, env, ssh-agent)
  selfmanage/      upgrade and uninstall support
  sftp/            SSH/SFTP client
  state/           per-job JSON manifest
  syncer/          polling loop, diff logic, worker pool, verification, retries
  verify/          streaming SHA-256 hashing
  webui/           local loopback Web UI
docs/
  guides/          user guides
  brand.md         brand identity and voice
  web-ui-design.md Web UI design
  assets/, brand/  visual assets
site/              static landing page
```

## Running checks

Run these before opening a PR:

```bash
gofmt -l .          # should print no files; format with `gofmt -w` as needed
go vet ./...
go test ./...
```

CI runs three jobs (`.github/workflows/ci.yml`):

- **build** — pure-Go build with `CGO_ENABLED=0`: `go build ./...`,
  `go vet ./...`, `go test ./...`.
- **menu-bar** — macOS runner builds `./cmd/sftpsyncbar` with `CGO_ENABLED=1` and
  runs `go test ./internal/menubar/`.
- **linux-tray** — Ubuntu runner installs GTK/AppIndicator headers, builds
  `./cmd/sftpsynctray` with `CGO_ENABLED=1`, and vets
  `./cmd/sftpsynctray ./internal/menubar/`.

The pure-Go job skips cgo packages, so if you change tray or menu-bar code, also
build the relevant binary locally with `CGO_ENABLED=1`:

```bash
# macOS
CGO_ENABLED=1 go build ./cmd/sftpsyncbar

# Linux (after installing the GTK/AppIndicator headers)
CGO_ENABLED=1 go build ./cmd/sftpsynctray
```

## Pull requests

- Keep PRs small and focused on one issue or change. Unrelated refactors or
  formatting churn make review harder.
- Add or update tests for behaviour changes. New logic with branches, loops, or
  parsing should have a focused test.
- Update docs when you change commands, config keys, flags, endpoints, or
  user-visible behaviour. If you add or change visual assets, place them under
  `docs/assets/` or `docs/brand/` and update the references.
- Never commit secrets, plaintext passwords, private keys, or real credentials.
  Use placeholders in examples and tests.
- Use the PR template (`.github/pull_request_template.md`) and describe how you
  verified the change.
- Link the issue the PR addresses, for example `Closes #64`.

## Issues

- Bug reports: use the bug report form and include version, OS/architecture,
  interface, and redacted reproduction steps. Do not paste secrets or plaintext
  passwords.
- Feature requests: use the feature request form and describe the problem before
  the proposed solution.
- Security issues: do **not** open a public issue. Follow
  [SECURITY.md](SECURITY.md) and report privately through
  [GitHub Security Advisories](https://github.com/r1chjames/sftp-sync/security/advisories/new).

Browse existing issues or open one at
<https://github.com/r1chjames/sftp-sync/issues>.

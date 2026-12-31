# Product & Feature Roadmap

All Milestones 1–4 are complete (`v0.1.11`, 15 closed issues) and closed on
GitHub. Milestones 5–9 are open on GitHub and ready for execution. Each issue
is scoped for one small PR or split into sub-PRs where noted (`L`).

## Product Owner decisions

- **Primary UI:** Embedded local Web UI (`sftpsync ui`, loopback-only with
  per-session token auth) paired with the lightweight `sftpsyncbar` tray app.
- **Distribution & signing:** Homebrew tap (e.g. `r1chjames/homebrew-tap`) is
  planned once the tap repo is created. macOS code-signing & notarization
  (#36) is **deferred** pending Apple Developer ID membership.
- **Landing page:** Static site hosted on GitHub Pages
  (`r1chjames.github.io/sftp-sync`).
- **Platforms:** macOS and Linux only. **Windows is intentionally out of scope
  for now.**
- **WIP note:** At the time this roadmap was filed, uncommitted local work for
  Live Photo / RAW+JPEG grouping existed in the shared checkout
  (`internal/syncer/group.go`, `internal/syncer/group_test.go`, and edits to
  `internal/syncer/syncer.go` and `README.md`) — tracked under #46.

---

## Completed milestones (closed)

- **Milestone 1 — Trustworthy live status** (3/3 closed)
- **Milestone 2 — Per-job controls** (5/5 closed)
- **Milestone 3 — Live macOS menu-bar experience** (3/3 closed)
- **Milestone 4 — Photo-library safety** (4/4 closed)

---

## Milestone 5 — Install, packaging & release polish

Goal: Make installing, updating, and uninstalling trustworthy, zero-friction,
and bug-free on macOS and Linux.

| Key | Issue | Size | Depends on | Summary |
| --- | --- | --- | --- | --- |
| 5.1 | [#31](https://github.com/r1chjames/sftp-sync/issues/31) Fix daemon log path mismatch and unify log location | S | — | Point LaunchAgent logs to `~/.local/share/sftpsync/sftpsyncd.log` to match `sftpsyncbar`; add rotation/size cap. |
| 5.2 | [#32](https://github.com/r1chjames/sftp-sync/issues/32) Wire version flag and subcommand into `sftpsync`, `sftpsyncd`, and `sftpsyncbar` | S | — | Wire GoReleaser `ldflags`, add `version`/`--version`, and stamp `Info.plist` metadata. |
| 5.3 | [#33](https://github.com/r1chjames/sftp-sync/issues/33) Harden `install.sh`: checksum verification, arch-aware macOS app, Linux systemd unit | M | #32 | SHA-256 verification (including `sftpsyncbar`), Intel macOS handling, `--no-gui`/`--no-service`/`--prefix`, Linux systemd user unit. |
| 5.4 | [#34](https://github.com/r1chjames/sftp-sync/issues/34) Add `sftpsync uninstall` and `sftpsync upgrade` | M | #32, #33 | Safe self-upgrade with checksum verification and clean uninstall with optional `--purge`. |
| 5.5 | [#35](https://github.com/r1chjames/sftp-sync/issues/35) Publish Homebrew formula and cask | M | #32, #33 | GoReleaser Homebrew formula (macOS/Linux + `brew services`) and macOS cask (pending tap repo). |
| 5.6 | [#36](https://github.com/r1chjames/sftp-sync/issues/36) Code-sign and notarize macOS binaries and `sftpsyncbar.app` | M | #32 | **Deferred:** waiting on Apple Developer ID credentials. |
| 5.7 | [#37](https://github.com/r1chjames/sftp-sync/issues/37) Refresh `README.md` and `CLAUDE.md` to match `v0.1.11` | S | — | Remove stale `v0.1.8` pin, check off SHA-256 verification, document `sftpsyncbar` and control endpoints. |

---

## Milestone 6 — Onboarding, configuration & credentials

Goal: Eliminate hand-edited YAML friction, plaintext passwords, and opaque
SSH/connection errors.

| Key | Issue | Size | Depends on | Summary |
| --- | --- | --- | --- | --- |
| 6.1 | [#38](https://github.com/r1chjames/sftp-sync/issues/38) Support human-readable job names across config, registry, API, CLI, and menu bar | S | — | Optional `name` field exposed in API, CLI, and `sftpsyncbar`. |
| 6.2 | [#39](https://github.com/r1chjames/sftp-sync/issues/39) Add structured logging (`log/slog`) and `sftpsync logs` command | M | #31 | Structured text/JSON logs with job context and `sftpsync logs [<id>] [-f]`. |
| 6.3 | [#40](https://github.com/r1chjames/sftp-sync/issues/40) Support secrets safely: env expansion, `password_file`, OS keychain, and key passphrases | M | — | `${ENV_VAR}`, `password_file`, Keychain/Secret Service helpers, encrypted SSH keys, plaintext warning. |
| 6.4 | [#41](https://github.com/r1chjames/sftp-sync/issues/41) Improve SSH ergonomics: `~/.ssh/config` aliases, host-key trust helper, and agent conn leak fix | M | — | Parse `~/.ssh/config`, close `ssh-agent` dial conn, actionable unknown-host-key errors. |
| 6.5 | [#42](https://github.com/r1chjames/sftp-sync/issues/42) Add `sftpsync validate` and `sftpsync test` (connection + dry-run scan) | M | #41 | Offline validation, SFTP connectivity/writability check, dry-run counts & sample paths, `--json`. |
| 6.6 | [#43](https://github.com/r1chjames/sftp-sync/issues/43) Add interactive `sftpsync init` setup wizard | M | #38, #40, #42 | Guided CLI setup with connection test, `0600` config write, and optional daemon add. |
| 6.7 | [#44](https://github.com/r1chjames/sftp-sync/issues/44) Allow in-place job config reload/update without losing job ID or manifest | M | #38 | `POST /jobs/{id}/reload`, optional `PUT /jobs/{id}/config`, and `sftpsync reload <id>`. |
| 6.8 | [#45](https://github.com/r1chjames/sftp-sync/issues/45) Add `sftpsync doctor` and `--json` output for scripting | S | #32, #39 | One-command diagnostics and machine-readable `--json` output. |

---

## Milestone 7 — Core photo & sync workflows

Goal: Complete photography-focused sync enhancements and persist visible sync
history.

| Key | Issue | Size | Depends on | Summary |
| --- | --- | --- | --- | --- |
| 7.1 | [#46](https://github.com/r1chjames/sftp-sync/issues/46) Finish and land Live Photo and RAW+JPEG grouping | M | — | Complete dir+stem grouping (local WIP exists), tests, and optional config flag decision. |
| 7.2 | [#47](https://github.com/r1chjames/sftp-sync/issues/47) Add include/exclude glob rules with clear precedence | M | — | Normalized remote-relative `include`/`exclude` globs with precedence tests. |
| 7.3 | [#48](https://github.com/r1chjames/sftp-sync/issues/48) Broaden capture-date metadata extraction (RAW, HEIC, video) | M | — | Extend beyond `goexif` for HEIC, CR3/DNG/ARW/NEF, and MOV/MP4 dates. |
| 7.4 | [#49](https://github.com/r1chjames/sftp-sync/issues/49) Add optional date-range filter for initial import | S | #42, #48 | Inclusive `since`/`until` bounds with dry-run counts. |
| 7.5 | [#50](https://github.com/r1chjames/sftp-sync/issues/50) Add per-job bandwidth limit and quiet-hours / schedule window | M | — | Token-bucket rate limit and timezone-aware quiet hours. |
| 7.6 | [#51](https://github.com/r1chjames/sftp-sync/issues/51) Persist recent sync history and per-file activity log | M | #39 | Bounded JSONL history, `GET /jobs/{id}/history`, and `sftpsync history [<id>]`. |
| 7.7 | [#52](https://github.com/r1chjames/sftp-sync/issues/52) Add desktop completion and failure notifications | S | #51 | Coalesced batch summaries on macOS (and optional `notify-send` on Linux). |

---

## Milestone 8 — Local Web UI & menu-bar polish

Goal: Ship an embedded local Web UI (`sftpsync ui`) alongside a polished
`sftpsyncbar` tray app on macOS and Linux.

| Key | Issue | Size | Depends on | Summary |
| --- | --- | --- | --- | --- |
| 8.1 | [#53](https://github.com/r1chjames/sftp-sync/issues/53) Design and prototype the `sftpsync` local Web UI information architecture | S | — | Wireframes, user flows, API contract checklist, and lightweight `go:embed` frontend choice. |
| 8.2 | [#54](https://github.com/r1chjames/sftp-sync/issues/54) Serve an embedded local Web UI (`sftpsync ui` with loopback + token auth) | M | #38, #45, #51, #53 | Strict `127.0.0.1` listener, per-session token/CSRF protection, embedded assets. |
| 8.3 | [#55](https://github.com/r1chjames/sftp-sync/issues/55) Build Web UI: Job Dashboard and Live Progress view | M | #54 | Live job cards, progress/throughput/ETA, controls, error banners, light/dark theme. |
| 8.4 | [#56](https://github.com/r1chjames/sftp-sync/issues/56) Build Web UI: Guided Add/Edit Job Wizard with live test and dry-run | L | #42, #44, #54 | Full visual creation/edit flow with live preview and reload without manifest loss. |
| 8.5 | [#57](https://github.com/r1chjames/sftp-sync/issues/57) Build Web UI: Activity History, Log Viewer, and System Diagnostics | M | #39, #45, #51, #54 | Searchable transfer history, live-tail logs, and visual `doctor` checklist. |
| 8.6 | [#58](https://github.com/r1chjames/sftp-sync/issues/58) Polish `sftpsyncbar` macOS menu-bar app | M | #32, #38, #54 | Job names, lift/paginate 10-job cap, Open Dashboard, Launch at Login, update badge. |
| 8.7 | [#59](https://github.com/r1chjames/sftp-sync/issues/59) Add Linux desktop tray companion | M | #54 | Reuse `internal/menubar` for Linux tray icon + Open Dashboard. |

---

## Milestone 9 — Landing page, docs & launch readiness

Goal: GitHub Pages product site, user guides, visual assets, and `v0.2.0` launch
readiness.

| Key | Issue | Size | Depends on | Summary |
| --- | --- | --- | --- | --- |
| 9.1 | [#60](https://github.com/r1chjames/sftp-sync/issues/60) Define product positioning, copy, and visual identity | S | — | Messaging, personas, SVG logo/icon refresh, palette, and Open Graph image. |
| 9.2 | [#61](https://github.com/r1chjames/sftp-sync/issues/61) Build static product landing page on GitHub Pages | M | #55, #60 | Fast static site deployed via GitHub Actions to `r1chjames.github.io/sftp-sync`. |
| 9.3 | [#62](https://github.com/r1chjames/sftp-sync/issues/62) Write end-to-end User Guides and Troubleshooting docs | M | #35, #43, #56 | Quickstart, NAS/phone/Pi recipes, SSH, photo sorting, backups, FAQ. |
| 9.4 | [#63](https://github.com/r1chjames/sftp-sync/issues/63) Add visual assets: UI screenshots, CLI demo GIF, and architecture diagram | S | #55, #58 | Dashboard/tray screenshots, `sftpsync init` GIF, and architecture SVG. |
| 9.5 | [#64](https://github.com/r1chjames/sftp-sync/issues/64) Overhaul `README.md` and add repo community files for `v0.2.0` launch | S | #35, #61, #63 | Badges, hero screenshot, site link, `SECURITY.md`, `CONTRIBUTING.md`, templates. |

---

## Future / explicitly gated (not yet filed as issues)

Keep out of active milestones until Milestone 4's safety guarantees have soaked
in real usage and Milestones 6–8 ship:

1. **Optional remote-deletion mirroring (safe-guarded)** — requires zero walk
   failures, explicit per-job opt-in, dry-run preview, move-to-trash/quarantine
   directory rather than hard delete, and a max-deletion circuit breaker.
2. **Post-sync shell hooks / webhooks** — trigger scripts or services (e.g.
   Immich / PhotoPrism rescan) after a batch finishes or fails.
3. **Multiple destinations / backup targets** — fan out one remote source to
   multiple local drives/directories.
4. **Bidirectional / upload sync evaluation** — explicitly decide whether
   `sftpsync` stays pull-only (recommended default) or scopes upload support.
5. **Windows support** — revisit after macOS + Linux install, Web UI, and
   tray experiences are complete.

---

## Definition of done for every issue

- Preserve atomic temp-file-to-final-file behavior and Unix-socket-only daemon
  default.
- Add focused unit/integration tests for changed behavior.
- Run `gofmt` on changed Go files, `go test ./...`, and `go vet ./...`
  (`go test -race ./...` when cgo is available).
- Update `README.md`, `config.yaml.example`, and CLI usage when user-visible
  behavior or configuration changes.
- Maintain backward compatibility for registry, manifest, and JSON response
  fields unless an issue explicitly documents a migration.

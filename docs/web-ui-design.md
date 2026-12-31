# sftpsync Local Web UI — Information Architecture & Prototype Design

Status: design baseline for Milestone 8 (`#53`), implementing issues `#54`–`#57`.
Source of truth for this document is the current `main` code (`internal/daemon/api.go`,
`internal/daemon/job.go`, `internal/daemon/daemon.go`, `internal/syncer/dryrun.go`,
`cmd/sftpsync/doctor.go`, `cmd/sftpsync/check.go`, `cmd/sftpsync/init.go`,
`internal/logfile/tail.go`, `internal/logfile/logfile.go`, `internal/config/config.go`,
`internal/menubar/menubar.go`). Where a proposed UI behaviour depends on an issue not
yet landed, it is marked **pending** and is not presented as available today.

## 1. Decisions & Constraints

### 1.1 Launch command and trust boundary

- Launch command: `sftpsync ui [--port <p>] [--no-open]`.
  - `--port` defaults to `0` (OS-assigned free loopback port); a fixed port is opt-in
    via `--port`.
  - `--no-open` skips launching the browser. Otherwise the CLI opens the printed
    loopback URL through the OS opener using an argv call (`open <url>` on macOS,
    `xdg-open <url>` on Linux), never through a shell.
  - The CLI prints the session URL containing a one-time bootstrap token. The token
    is never logged by the UI server or sent to the daemon.
- `sftpsyncd` remains **Unix-socket-only**: `~/.local/share/sftpsync/daemon.sock`
  (mode `0600`), no TCP listener. The Web UI never changes that.
- `sftpsync ui` is a same-user loopback proxy:
  - Listens strictly on `net.Listen("tcp", "127.0.0.1:<port>")` — literal IPv4
    loopback. It must not bind `localhost` (which can bind `::1`/dual-stack) or
    `0.0.0.0` / `::`.
  - Serves embedded static assets and `/api/*` routes from the same origin.
  - Proxies job operations to the daemon over its Unix socket using the same
    `internal/apiclient` contract (or an internal Unix-socket HTTP client).
  - Validates the `Host` header equals `127.0.0.1:<port>` to block DNS-rebinding
    attacks.
- Session authentication and CSRF:
  1. `sftpsync ui` generates a per-process random bootstrap token (at least 32
     bytes from `crypto/rand`, base64url) and prints
     `http://127.0.0.1:<port>/#token=<bootstrap-token>`.
  2. The token is handed off in the **URL fragment**, not the query string, so it
     is not written to server access logs, `Referer` headers, or browser history.
  3. The shell JavaScript reads `location.hash`, clears it with
     `history.replaceState`, and calls `POST /api/session` with the bootstrap token.
  4. The UI server consumes the single-use bootstrap token, creates an in-memory
     session, and sets an `HttpOnly; SameSite=Strict; Path=/` cookie
     (`sftpsync_session`; no `Secure` flag because the transport is loopback HTTP).
     The response returns a per-session CSRF token to hold in JS memory.
  5. On page reload, `GET /api/session` (authenticated by the cookie) returns the
     current CSRF token. If the cookie is missing/expired the UI shows the
     "re-open the URL printed by `sftpsync ui`" state.
  6. Every state-changing route (`POST`, `PUT`, `DELETE`) requires: a valid session
     cookie, `X-CSRF-Token` matching the session CSRF token, and an `Origin` header
     equal to `http://127.0.0.1:<port>`. Read routes require the session cookie and
     the loopback `Host` check. Reject mismatches with `403`; reject missing/invalid
     session with `401`. The bootstrap exchange (`POST /api/session`) is the sole
     write exception: it is authenticated by the single-use bootstrap token and
     still requires valid loopback `Host`/`Origin`; it needs no cookie or CSRF
     token because none exists yet.
- Secrets policy:
  - Never return secret file contents, key material, keychain values, environment
    variable values, or plaintext passwords to the browser.
  - The wizard does not accept a plaintext `password:`; it offers only `ssh-agent`,
    `key_path`, `password_file`, `password_keychain` (plus optional passphrase
    references for keys). Legacy configs with plaintext `password:` surface the
    existing `config.Warnings()` text ("sftp.password is set as plaintext…") and
    must be migrated to a secret reference before saving from the UI.
  - Newly created config files are written atomically with mode `0600` into
    `~/.config/sftpsync/jobs/` (directory `0700`), matching `sftpsync init`.
- Response/security headers on loopback responses:
  - `Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'`
  - `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`,
    `Cache-Control: no-store` on `/api/*`, `X-Frame-Options: DENY`.
- Daemon errors are plain text (`http.Error`/`writeJobError`), while success
  responses are JSON (`writeJSON`). The UI must parse both correctly.

### 1.2 Frontend stack

- **Vanilla HTML5 + modern CSS + modular ES2022 JavaScript**, embedded in the
  `sftpsync` binary with `go:embed`.
- No Node/npm/frontend build step is required to build or test `sftpsync`.
- CSS uses custom properties with light defaults and a
  `@media (prefers-color-scheme: dark)` override; no external fonts, CDNs, images,
  or network requests beyond same-origin `/api/*`.
- JS is split into small ES modules (`router.js`, `api.js`, `jobs.js`,
  `wizard.js`, `logs.js`, `doctor.js`) loaded by `index.html`. State is in memory;
  no `localStorage`/`sessionStorage` for secrets or CSRF tokens.
- Hash routing (`#/`, `#/jobs/:id`, `#/jobs/new`, `#/jobs/:id/edit`,
  `#/activity`, `#/logs`, `#/diagnostics`) keeps the token fragment handoff simple
  and needs no server-side SPA fallback beyond serving `index.html` for `/`.
- Testability: pure Go handler tests for the loopback server/proxy plus a headless
  Chrome smoke pass (Playwright/Chrome DevTools) for the embedded pages. Small
  footprint: embedded assets are a few hundred KB uncompressed, no runtime
  dependencies.
- Proposed package layout for `#54`:
  - `internal/webui/embed.go` (`//go:embed assets`) and `internal/webui/assets/`
  - `internal/webui/server.go` (loopback listener, session/CSRF, static serving,
    headers)
  - `internal/webui/proxy.go` (allowlisted daemon proxy + local proxy routes)
  - `cmd/sftpsync/ui.go` (flags, URL print, browser open, lifecycle)
  - Shared doctor runner extracted to `internal/doctor` if `#54`/`#57` must call it
    outside `cmd/sftpsync` (currently `runDoctorChecks` lives in
    `cmd/sftpsync/doctor.go`).

### 1.3 Platforms and non-goals

- Supported: macOS and Linux only (same as the rest of the project).
- Windows is explicitly out of scope for now.
- Out of scope for this UI: remote/LAN access, a daemon TCP listener, text
  terminal/mobile layouts beyond a usable responsive sidebar collapse, upload
  sync, remote deletion, and `POST /shutdown` exposure.

## 2. Information Architecture & Navigation

### 2.1 Navigation shell

Desktop (>= 900px): fixed left sidebar (220px) with app title/version, nav items,
and daemon/session status footer. Viewport < 900px: the sidebar collapses into a
top bar with a menu button and slide-over drawer. A persistent top banner area
under the header is reserved for daemon-down/error notices. A skip-to-content
link is the first focusable element.

Navigation items and routes:

| Label | Route | Purpose | Primary issue |
| --- | --- | --- | --- |
| Dashboard | `#/` | Aggregate header + job cards, controls, onboarding CTA | #55 |
| Add Job | `#/jobs/new` | Four-step creation wizard with dry-run | #56 |
| Job Detail | `#/jobs/:id` | Live progress, error banner, actions, history table | #55, #57 |
| Edit Job | `#/jobs/:id/edit` | Four-step wizard prefilled from redacted config | #56 |
| Activity / History | `#/activity` | Cross-job recent transfer outcomes (pending #51) | #57 |
| Logs | `#/logs` | Live-tail log viewer with job/level filters | #57 |
| Diagnostics | `#/diagnostics` | Visual `doctor` checklist with `fix` text | #57 |

```
┌──────────────────────────┬──────────────────────────────────────────────┐
│ sftpsync                 │ [ hamburger (mobile) ]  page title   [theme] │
│                          ├──────────────────────────────────────────────┤
│ ● Dashboard              │  [!] daemon unreachable / session banner...  │
│ + Add Job                ├──────────────────────────────────────────────┤
│ ☰ Activity / History     │                                              │
│ ▤ Logs                   │              view content                    │
│ ✓ Diagnostics            │                                              │
│                          │                                              │
│ daemon: connected        │                                              │
│ v0.2.0                   │                                              │
└──────────────────────────┴──────────────────────────────────────────────┘
```

### 2.2 User flows

```mermaid
flowchart TD
    Launch["sftpsync ui prints<br/>http://127.0.0.1:port/#token=..."] --> Session["POST /api/session<br/>fragment token ready"]
    Session --> Shell["App shell + sidebar"]
    Shell --> Dashboard["Dashboard route /"]
    Shell --> AddJob["Add Job route /jobs/new"]
    Shell --> Activity["Activity / History route /activity"]
    Shell --> Logs["Logs route /logs"]
    Shell --> Diagnostics["Diagnostics route /diagnostics"]

    Dashboard -->|"select job card"| JobDetail["Job Detail route /jobs/:id"]
    Dashboard -->|"Pause / Resume / Sync Now"| CardAction["POST /api/jobs/:id/{action}<br/>refresh from 202 JobResponse"]
    Dashboard -->|"Open Destination"| OpenDest["POST /api/jobs/:id/open-destination<br/>new proxy route"]
    Dashboard -->|"Remove"| RemoveModal["Confirm remove modal"]
    Dashboard -->|"Edit"| EditJob["Edit Job route /jobs/:id/edit"]
    Dashboard -->|"empty CTA"| AddJob

    CardAction --> Dashboard
    RemoveModal -->|"confirm DELETE /api/jobs/:id"| Dashboard

    JobDetail -->|"Pause / Resume / Sync Now / Reload"| DetailAction["POST /api/jobs/:id/{action}"]
    JobDetail -->|"Remove"| RemoveModal
    JobDetail -->|"Edit"| EditJob
    JobDetail -->|"View logs for job"| LogsFiltered["Logs route /logs?job=:id"]
    JobDetail -->|"History table (after issue 51)"| JobHistory["GET /api/jobs/:id/history"]

    AddJob --> Step1["Step 1 Connection & Auth"]
    Step1 --> Step2["Step 2 Paths & Organization"]
    Step2 --> Step3["Step 3 Schedule & Limits"]
    Step3 --> Step4["Step 4 Test Connection & Preview<br/>POST /api/test"]
    Step4 -->|"Save new"| SaveNew["POST /api/configs (0600 YAML)<br/>then POST /api/jobs (POST /jobs)"]
    SaveNew --> JobDetail

    EditJob -->|"GET /api/jobs/:id/config sanitized"| Step1
    Step4 -->|"Save edit"| SaveEdit["PUT /api/jobs/:id/config<br/>reloads, keeps ID + manifest"]
    SaveEdit --> JobDetail

    Logs --> LogsFiltered
    LogsFiltered -->|"GET /api/events?topic=logs SSE or polling"| LogStream["Live log lines"]
    Diagnostics --> Doctor["GET /api/doctor"]
    Activity --> HistoryPending{"issue 51 landed?"}
    HistoryPending -->|"yes"| GlobalHistory["Global outcome table"]
    HistoryPending -->|"no"| HistoryEmpty["Dependency notice + empty state"]
```

Modal/drawer flows:

- Remove job confirmation modal (destructive; focus trapped, `Escape` closes,
  confirm button labelled with job name). Calls `DELETE /api/jobs/{id}`.
- Mobile navigation drawer (focus-trapped, `Escape` closes).
- Copyable error/details drawer is avoided where possible; Job Detail shows error
  inline and Logs uses a line-detail drawer for pretty-printed JSON.
- Dry-run result panel in wizard is inline in step 4 (collapsible warnings/sample
  list), not a modal.

### 2.3 Data refresh model

- The browser subscribes to `GET /api/events?topic=jobs` (SSE) for job snapshots.
  The loopback proxy derives snapshots by polling `GET /jobs` over the daemon Unix
  socket at adaptive cadence matching `internal/menubar/menubar.go`:
  - 1 second when any job has phase `scanning` or `downloading` (or daemon is
    unreachable, so recovery is noticed quickly).
  - 30 seconds when all jobs are idle, paused, or error.
  - Immediate refresh after every control action (the 202/200 response includes
    the updated `JobResponse`, so the card updates without waiting).
- If SSE is unavailable/disconnected, the UI falls back to polling `GET /api/jobs`
  with the same adaptive intervals and shows a "reconnecting, using polling"
  subtle status. SSE events carry a full `JobResponse[]` snapshot (no diff protocol
  needed for small job counts).
- Throughput/ETA are computed in the browser from snapshots (see §3.1); they never
  depend on fields the daemon does not expose.

## 3. Wireframes & Layout Notes

All timestamps are ISO 8601 from the API; render in local time. Treat zero values
(sentinel `0001-01-01T00:00:00Z`) as "never". Byte formatting follows
`internal/humanize` (`Bytes`, `Percent` clamped, `BytePair`; show `—` when total
<= 0). Error detail text is always the raw daemon error message, copyable.

### 3.1 Dashboard (#55)

Route `#/`. Data: `GET /api/jobs` (array of `JobResponse`). Connection summary
(`sftp.host`, `sftp.port`, `sftp.user`, `sftp.remote_path`) is fetched through the
new loopback route `GET /api/jobs/{id}/config` and cached per job, because current
`JobResponse` exposes `name`, `config_path`, `local_path`, `added_at`, and
`status`, but **not** `sftp.host`/`remote_path`.

```
┌─ Dashboard ───────────────────────────────────────────────────────────┐
│ [ Jobs: 3 ] [ Active: 1 ] [ Errors: 0 ] [ Progress: 1.4 MB / 5.0 MB  ]│
│ [ Aggregate throughput: 2.1 MB/s   ETA: 00:01:42 (computed locally)  ]│
├───────────────────────────────────────────────────────────────────────┤
│ ┌─ Job card: Sony A7IV ────────────────────────────────────────────┐  │
│ │ photos.example.com:/photos         →  ~/Pictures/sftp-sync      │  │
│ │ [Downloading] [paused_by_schedule]                               │  │
│ │ Files: 19/64 complete, 0 failed, 0 skipped, 45 remaining         │  │
│ │ Bytes: [██████░░░░░░░░] 1.4 MB of 5.0 MB (28%)  speed ETA        │  │
│ │ Current: IMG_0042.CR3 — 900.0 KB of 3.1 MB (28%)                 │  │
│ │ Last success: 2024-06-15 11:00:05                                │  │
│ │ ⚠ copy failed: permission denied                      [details] │  │
│ │ [Pause] [Sync Now] [Open Destination] [Edit] [Remove]            │  │
│ └──────────────────────────────────────────────────────────────────┘  │
│ ┌─ Job card: Archive (idle) ───────────────────────────────────────┐  │
│ │ archive.example.com:/backup        →  ~/Backups/archive         │  │
│ │ [Idle]  Last success: never  [Resume? no] [Sync Now] ...          │  │
│ └──────────────────────────────────────────────────────────────────┘  │
└───────────────────────────────────────────────────────────────────────┘

Empty state (jobs.length == 0):
┌───────────────────────────────────────────────────────────────────────┐
│                         No sync jobs yet                             │
│        Add a job in four steps, test the connection, and save.        │
│                    [ Add your first job ]                             │
│        Prefer the terminal? Run:  sftpsync init                       │
└───────────────────────────────────────────────────────────────────────┘
```

Aggregate header fields (all derived locally):

- **Jobs**: `jobs.length`.
- **Active**: count of jobs with `status.phase` in `scanning`, `downloading`
  (matching `menubar.activePhases`; a paused job draining a batch still counts).
- **Errors**: count of jobs with `status.last_error` non-empty
  (`StatusPrefix` uses the same precedence).
- **Aggregate progress**: sum `status.bytes_completed` / sum `status.bytes_total`
  across jobs whose `status.phase == "downloading"` (same rule as
  `menubar.MenuStatusFor`), rendered with `humanize.BytePair`/`Percent`.
- **Aggregate throughput/ETA**: local deltas of summed `bytes_completed` over
  elapsed time while at least one job is downloading; ETA is remaining bytes
  (`bytes_total - bytes_completed` summed across downloading jobs) divided by a
  smoothed rate. Show `—` if total <= 0 or rate <= 0.

Job card field mapping:

| Card element | Source | Notes |
| --- | --- | --- |
| Title | `name` | Server populates `JobResponse.name` from `DisplayName()` (config `name` fallback to config filename stem, then ID). |
| Host/remote subtitle | `GET /api/jobs/{id}/config` non-secret summary: `sftp.host`, `sftp.port`, `sftp.user`, `sftp.remote_path` | Not present in `JobResponse` today; load lazily via proxy; fallback to `—` on error. |
| Destination | `local_path` | Read-only configured destination from `JobResponse`; fallback `—`. |
| Phase badge | `status.phase`, `status.paused`, `status.paused_by_schedule` | Badge text (not colour-only): `idle`, `scanning`, `downloading`, `paused`, `error`; if `paused` and phase is still `scanning`/`downloading`, show `downloading (paused)` per `humanize.Phase`; when `paused_by_schedule` is true, add a separate "Paused by schedule" badge (quiet-hours gate; `phase` is generally `paused` while waiting). |
| File progress | `batch_total`, `completed`, `failed`, `skipped`, `remaining`; fallback `files_total`/`eligible_files` | When `batch_total > 0`, show handled = `completed + failed + skipped` capped at `batch_total` (mirrors `menubar.attemptedFiles`). When no batch, show `files_total` discovered files. |
| Byte progress bar | `bytes_completed` / `bytes_total` | `humanize.Percent` returns no percentage when total <= 0; show `—`, never 0% or divide-by-zero. Clamp visual width 0–100%. |
| Speed / ETA | computed from `bytes_completed` deltas, `started_at`, and batch totals | Reset on batch change (`started_at` changes or `batch_total` resets). Show per-file speed using `current_file_bytes_completed`/`current_file_bytes_total` if desired. |
| Current file | `current_file`, `current_file_bytes_completed`, `current_file_bytes_total` | Show basename plus full path on hover/title; absent while paused/idle. |
| Last success | `last_successful_sync` | "never" if zero. |
| Error | `last_error` | Truncated on card with full text in a title/accessible detail link; omitted when empty. |
| Actions | see below | Buttons use native `<button>` with `aria-label` including job name. |

Card actions:

- **Pause** (shown when `paused == false`): `POST /api/jobs/{id}/pause` → 202
  `JobResponse`; hide/disable while request in flight. 404 unknown job; 500
  registry persist failure (runtime state rolled back by daemon — show error).
- **Resume** (shown when `paused == true`): `POST /api/jobs/{id}/resume` → 202
  `JobResponse`; triggers an immediate scan request (quiet hours can delay it).
- **Sync Now** (disabled while `paused == true` with tooltip "Resume first";
  coalesced by daemon if a cycle is running; quiet hours defer it until window
  ends): `POST /api/jobs/{id}/sync` → 202 `JobResponse`.
- **Open Destination**: `POST /api/jobs/{id}/open-destination`; disabled if
  `local_path` empty.
- **Edit**: navigate to `#/jobs/{id}/edit`.
- **Remove**: confirm modal then `DELETE /api/jobs/{id}` → 204; error body shown
  on non-204.

### 3.2 Job Detail (#55/#57)

Route `#/jobs/:id`. Data: `GET /api/jobs/{id}` (404 → "job not found" with link
back to Dashboard), live updates from `/api/events`, plus sanitized config read for
host/remote display.

```
┌─ ← Dashboard / Sony A7IV ─────────────────────────────────────────────┐
│ id: abc12345  [Copy]   config: ~/.config/sftpsync/jobs/sony-a7iv.yaml │
│ host: photos.example.com:22  user: me  remote: /photos                │
│ destination: ~/Pictures/sftp-sync  [Copy] [Open Destination]          │
├───────────────────────────────────────────────────────────────────────┤
│ [Downloading] [Paused by schedule? separate badge]  started: 12:00:05 │
│ Batch: 18/64 complete · 0 failed · 0 skipped · 46 remaining           │
│ Bytes: [██████░░░░░] 1.4 MB of 5.0 MB (28%) · speed · ETA             │
│ Current file: IMG_0042.CR3 — 900.0 KB of 3.1 MB (28%)                 │
│ Files total: 64   Eligible: 64   Pending: 46                          │
│ Last sync: 12:00:05   Last success: 11:00:05                          │
├───────────────────────────────────────────────────────────────────────┤
│ ⚠ Error (copyable): copy failed: /photos/IMG_0042.CR3: permission     │
│   denied                                                     [Copy]   │
├───────────────────────────────────────────────────────────────────────┤
│ Quick actions: [Pause/Resume] [Sync Now] [Reload] [Edit] [Remove]     │
│ [View logs for this job]                                              │
├─ Recent transfer history (#57, depends on #51) ───────────────────────┤
│ Outcome: [All] [Imported] [Renamed] [Skipped] [Failed]  Search: [...] │
│ Time             File                         Outcome   Size  Detail   │
│ 12:00:04         /photos/IMG_0041.CR3           imported  28 MB  —     │
│ 12:00:02         /photos/IMG_0039.JPG           renamed   3 MB  IMG_0039-2.JPG │
│ (until GET /jobs/{id}/history exists: explanatory empty state)        │
└───────────────────────────────────────────────────────────────────────┘
```

- Live metrics come from `StatusResponse` fields: `phase`, `paused`,
  `paused_by_schedule`, `started_at`, `last_sync`, `last_successful_sync`,
  `files_total`, `pending`, `eligible_files`, `batch_total`, `completed`, `failed`,
  `skipped`, `remaining`, `bytes_total`, `bytes_completed`, `current_file`,
  `current_file_bytes_total`, `current_file_bytes_completed`, `last_error`.
- Error banner is full, untruncated, copyable (`navigator.clipboard.writeText`,
  fallback select-all), with `role="alert"`; hidden when `last_error` is absent.
  It stays visible until a newer status clears it (daemon clears on successful
  cycle).
- **Reload** (`POST /api/jobs/{id}/reload` → 200 `JobResponse`): re-reads the job's
  YAML from `config_path` and swaps the syncer while keeping the job ID, manifest
  path, `added_at`, and paused state. 400 (`invalid config`) leaves the old syncer
  and config untouched; display server error text. Useful after hand-editing YAML.
- Transfer history table:
  - **Pending dependency #51** — no history endpoint or persistence exists in the
    current code. Contract proposed for `#51`: `GET /jobs/{id}/history` returning
    bounded items with time, remote path, outcome (`imported`, `renamed`, `skipped`,
    `failed`), bytes, and optional error; outcome filter query/filtering in UI.
  - The table includes filter chips/buttons for `all`, `imported`, `renamed`,
    `skipped`, `failed` and a text search; server-side pagination/cursor if `#51`
    provides it, otherwise bounded newest-first list.
  - Empty state differentiates "no history yet" from "history requires #51".

### 3.3 Add / Edit Job Wizard (#56)

Routes: `#/jobs/new` (POST new job) and `#/jobs/:id/edit` (load redacted config,
PUT update). Shared four-step stepper; step navigation is keyboard accessible with
a fieldset/legend per step, Back/Next buttons, and an error summary at the top of
the current step linked to invalid fields.

```
┌─ Add Job ─────────────────────────────────────────────────────────────┐
│ (1) Connection & Auth ─ (2) Paths & Organization ─ (3) Schedule &     │
│ Limits ─ (4) Test Connection & Preview                                │
├───────────────────────────────────────────────────────────────────────┤
│ [step panel content]                                                  │
│                                                                       │
│                                   [Cancel]  [Back]  [Next / Save]     │
└───────────────────────────────────────────────────────────────────────┘
```

**Step 1 — Connection & Auth.** Exact YAML keys under `sftp:`:

| Field | YAML key | Rules / UI |
| --- | --- | --- |
| Job name | `name` | Optional; trimmed; displayed on cards; falls back to config filename stem/ID. |
| Host | `sftp.host` | Required. |
| Port | `sftp.port` | Default `22`; config loader defaults to 22; validate 1–65535. |
| User | `sftp.user` | Required. |
| Auth method (radio) | see below | Four options only; **no plaintext `password` input**. |
| Remote path | `sftp.remote_path` | Required (put in step 1 or 2; step 2 per brief). |

Auth method mapping (exactly one credential reference group, matching
`config.go` validation):

- **ssh-agent**: no credential key set (agent used when no password/key is set).
- **key**: `sftp.key_path` (required for this option, `~` expanded by loader) plus
  optional one of `sftp.passphrase_file` or `sftp.passphrase_keychain` (never both;
  loader rejects both).
- **keychain**: `sftp.password_keychain` (reference such as `sftpsync/<slug>`);
  loader rejects combining with `password` or `password_file`.
- **password_file**: `sftp.password_file` (path to secret file; loader rejects
  combining with `password` or `password_keychain`).
- Optional beta field not exposed in the wizard v1: `sftp.insecure_ignore_host_key`
  remains YAML-only and defaults false (recommended false).

**Step 2 — Paths & Organization.**

| Field | YAML key | Rules / UI |
| --- | --- | --- |
| Remote path | `sftp.remote_path` | Required; shown here if not in step 1. |
| Local destination | `local_path` | Required; `~` expansion is performed by `config.Load`; show resolved path preview. |
| Folder structure | `sync.folder_structure` | One of `none`, `year`, `year_month`, `year_month_day`; config validation defaults empty to `none` (wizard default can be `year_month` like `sftpsync init`). |
| Group sidecars | `sync.group_sidecars` | Bool; nil defaults to `true`; keep RAW+JPEG / Live Photo / sidecar stems together. |
| Extensions | `sync.extensions` | List of lowercase extensions with leading dot; empty/omitted = all files. Presets matching `init.go`: `photos` = `.jpg,.jpeg,.png,.heic,.tiff`; `raw+jpeg` = `.jpg,.jpeg,.heic,.raw,.cr2,.cr3,.arw,.nef,.dng,.mov`; `all` = omit/empty; `custom` = comma-separated input. |
| Include / exclude globs | `sync.include` / `sync.exclude` (**pending #47**) | Not present in `internal/config/config.go` at the time of this design. Reserve the UI controls behind a "planned" state or omit until #47 lands; do not emit unknown keys before then. |
| Collision policy | `sync.collision_policy` | One of `error`, `skip`, `rename`; default when empty is `rename` (safe default). |
| Verify | `sync.verify` | One of `size`, `sha256`; default `size`; `sha256` reads remote file to verify and stores digest. |

**Step 3 — Schedule & Limits.**

| Field | YAML key | Rules / UI |
| --- | --- | --- |
| Poll interval | `sync.interval` | Positive Go duration (e.g. `60s`, `5m`); must be > 0; default `60s`. |
| Workers | `sync.workers` | Concurrent download workers; default `4`; loader normalizes `<= 0` to `4`. |
| Max attempts | `sync.max_attempts` | 1–10; default `3` when 0. |
| Bandwidth limit | `sync.max_bytes_per_sec` | Integer >= 0; `0` means unlimited; negative rejected. Label with humanized equivalent. |
| Quiet hours | `sync.quiet_hours.start`, `.end`, `.timezone` | Optional block. `start`/`end` are 24-hour `HH:MM`, start must differ from end; windows wrap past midnight when start > end; `timezone` is an IANA name, defaults to UTC, and an unknown zone is rejected by `config.Load`. Explain that quiet hours defer every scan/download start (including manual Sync Now) and publish `paused_by_schedule: true`; manual Pause is independent. |

**Step 4 — Test Connection & Preview.** Calls `POST /api/test` with the
non-secret form payload. The proxy builds a temporary YAML config with mode `0600`,
validates it via `config.Load`, runs `syncer.NewDryRunner().DryRun(ctx, cfg)` (same
behaviour as `sftpsync test --json`), and deletes the temp file. No destination
files are written; the dry-run probes the nearest existing ancestor for
writability and calls `syncer.AvailableBytes` for free space.

Display fields from `syncer.DryRunResult` (and `testOutput`/`DryRunFile`):

- `connected` → "Connected: yes/no"; `error` (if any) shown in an alert panel with
  retry.
- `remote_files` (walked), `eligible_files`, `eligible_bytes` (humanized). Excluded count = `remote_files - eligible_files` (derived; the dry-run result has no separate `excluded` field).
- `sample`: up to 10 entries of `{path, size}` (humanized size).
- `destination_path`, `destination_writable`.
- `free_bytes`, `free_space_known`, `free_space_sufficient` (show "unknown" when
  `free_space_known` is false; "insufficient" when `free_space_sufficient` false).
- `warnings[]` (e.g. incomplete remote walk summary, free-space probe unknown).
- Existing `testOutput` wrapper fields if mirroring CLI JSON: `ok`, `valid`,
  `config_path`, `name`.

Save behaviour:

- **Add**: write YAML atomically (`0600`, directory `0700`) to
  `~/.config/sftpsync/jobs/<slug>.yaml` (slug from name/host like
  `sftpsync init`; prompt/HTTP 409 on existing file). Then call `POST /jobs` with
  `{"config_path": "<absolute path>"}` (201 `JobResponse`). If the daemon is
  unreachable, keep the saved config and show its path plus
  `sftpsync add <path>` so the user can add later (same semantics as `init`).
- **Edit**: load sanitized config via `GET /api/jobs/{id}/config` (non-secret
  fields plus auth-method references; plaintext password is never returned, only
  a `has_plaintext_password` flag + warning text). Saving sends YAML
  (`Content-Type: application/x-yaml`, <= 1 MiB) to `PUT /jobs/{id}/config`. The
  daemon validates a `0600` temp file, atomically replaces `config_path`, and
  reloads in place, preserving job ID, manifest path, `added_at`, and paused state;
  on validation/reload failure the original config and running syncer are restored
  (400 `invalid config`, 404 unknown, 500 start/registry failure). Untouched secret
  references are preserved server-side; the wizard never needs to display secret
  values. If a legacy plaintext password exists, block save with its warning and
  require choosing a reference auth method.
- Do not send `state_path` from the UI; the daemon always overrides it to
  `~/.local/share/sftpsync/jobs/<id>.json`.

### 3.4 Logs Viewer & Diagnostics (#57)

#### Logs Viewer (`#/logs`)

Data: new loopback proxy route `GET /api/logs` plus SSE
`GET /api/events?topic=logs&...` (or polling `GET /api/logs?follow=1`). Source is
`internal/logfile.DefaultPath()` = `~/.local/share/sftpsync/sftpsyncd.log`
(rotates to `.1` at `logfile.DefaultMaxBytes` = 10 MiB); `sftpsync logs` defaults
to 100 lines and `-f` follow, and the UI should mirror those defaults. Daemon
`--log-format text|json` and `--log-level` determine line shape; the UI handles
both.

```
┌─ Logs ────────────────────────────────────────────────────────────────┐
│ Job: [All jobs ▾]  Level: [All ▾]  Format: [Auto/Text/JSON ▾]          │
│ Lines: [100] [x] Follow  [|| Pause scroll] [Copy snippet] [Clear view]│
│ Status: ● live   (paused: 3 new entries below)                        │
├───────────────────────────────────────────────────────────────────────┤
│ 12:00:06 INFO  [abc12345] job control requested action=resume         │
│ 12:00:05 WARN  daemon log file is over limit ...                      │
│ {"time":"...","level":"ERROR","msg":"sync error","job_id":"abc12345"} │
│   → pretty JSON details (click line to expand)     [Copy line]       │
└───────────────────────────────────────────────────────────────────────┘
(empty state: "No daemon log yet at ~/.local/share/sftpsync/sftpsyncd.log.
  Start sftpsyncd to create it." — with daemon-down banner if applicable)
```

- Job filter uses the existing `logfile` matching semantics: JSON log records with
  a `job_id` field equal to the selected job ID, or text log tokens `job_id=<id>`
  / `job <id>` (word-boundary matched in `logfile/tail.go`). Note: `syncer.go`
  emits some stdlib `log.Printf` lines without `job_id`; those appear only under
  "All jobs" until logging is unified, and the UI should say so in the filter
  helper text.
- Level filter: `debug`, `info`, `warn`, `error`, `all`; detect JSON
  `"level"` value or text `level=<LEVEL>` / `[LEVEL]` case-insensitively, preserving
  lines that do not parse (shown as raw/unknown).
- Text vs JSON: auto-detect per line; JSON expands to structured fields with
  `job_id`/`level`/`msg` highlighted; render raw text otherwise.
- Follow/live tail: stream appended lines (proxy polls/rotates like
  `logfile.Run`: if file size shrinks/rotates, reset offset to 0; 100 ms follow
  interval in the CLI, proxy may use a comparable short poll/SSE push). `Pause
  scroll` freezes auto-scroll and buffers new lines, showing a "N new entries"
  button; it must not freeze the stream silently. Copy snippet copies visible
  filtered lines (capped, e.g. 500 lines) as plain text.
- Never expose the config file contents or secret values through logs; ensure
  proxy access logs do not record session cookies, CSRF tokens, or the bootstrap
  token. Cap requested lines (e.g. max 5000) and read only the daemon log path.

#### Diagnostics / Doctor (`#/diagnostics`)

Data: new loopback route `GET /api/doctor` running the same checks as
`sftpsync doctor --json` (`runDoctorChecks` in `cmd/sftpsync/doctor.go`, extract to
shared package if needed). Response shape `doctorReport`:
`{ok, version, checks:[{name, status, detail, fix}]}`, where `status` is `ok`,
`warn`, or `fail` and `fix` is omitted when empty.

```
┌─ Diagnostics ─────────────────────────────────────────────────────────┐
│ sftpsync doctor (version v0.2.0)      [Refresh]   Overall: [OK]      │
│ 9 checks: 6 ok · 2 warnings · 1 failure                              │
├───────────────────────────────────────────────────────────────────────┤
│ [FAIL] socket    socket permissions 0644 on ~/.local/.../daemon.sock   │
│        fix: chmod 600 ~/.local/share/sftpsync/daemon.sock   [Copy]   │
│ [WARN] ssh_agent SSH_AUTH_SOCK is not set                             │
│        fix: run eval $(ssh-agent) and ssh-add if using agent auth ... │
│ [WARN] known_hosts no known_hosts file at ~/.ssh/known_hosts          │
│        fix: add host keys with `ssh-keyscan -H <host> >> ~/.ssh/known_hosts` │
│ [OK]   version   sftpsync version v0.2.0                              │
│ [OK]   daemon    daemon reachable (3 job(s))                          │
│ [OK]   registry  3 job(s) registered                                  │
│ [OK]   job_configs 3 job config(s) valid                              │
│ [OK]   log_file  log file at ~/.local/share/sftpsync/sftpsyncd.log is 12.3 KB │
│ [OK]   disk_space ~/Pictures/sftp-sync: 250.0 GB free                 │
└───────────────────────────────────────────────────────────────────────┘
```

- The nine check names from the current implementation: `version`, `daemon`,
  `socket`, `registry`, `job_configs`, `ssh_agent`, `known_hosts`, `log_file`,
  `disk_space`.
- Badges use text + icon/colour (`ok` / `warn` / `fail`), never colour alone.
  `detail` is shown verbatim; `fix` is rendered in monospace with a Copy button.
- Doctor is read-only; it must not mutate config/socket/registry. `job_configs`
  warnings can mention plaintext password/permission problems without including
  secret values (`config.Warnings()` never includes secret values), which is safe
  to display.
- If the daemon is down, the doctor still returns the daemon check failure and
  the rest of local checks; the UI banner notes the daemon issue and Refresh is
  available.

### 3.5 Activity / History view (`#/activity`, pending #51)

Navigation item reserved for `#57` after `#51` lands. Layout: cross-job table of
recent file outcomes with columns Time, Job (name/id), Remote file, Outcome
(`imported`, `renamed`, `skipped`, `failed`), Bytes, Error; filters for job, outcome,
and text search; empty state. Until `#51` provides persistence and an API, the page
renders a dependency notice ("Transfer history requires #51") rather than mocking
data. Job Detail hosts the same table scoped to one job.

## 4. API Contract Checklist

The browser can only reach `sftpsync ui` on `127.0.0.1`; every daemon endpoint is
reached through the loopback proxy's `/api/*` surface. All routes require the
loopback `Host` check and the session cookie (except the bootstrap
`POST /api/session`, authenticated by its single-use token); state-changing routes
additionally require `Origin: http://127.0.0.1:<port>` and `X-CSRF-Token`. Daemon
success responses are JSON; daemon failures are `text/plain` error bodies with an
HTTP status. Proxy routes inherit those status codes and pass error text through
without exposing secrets.

| UI operation | Browser → loopback route | Upstream / implementation | Status | Request / response fields | Security rules |
| --- | --- | --- | --- | --- | --- |
| Exchange bootstrap token | `POST /api/session` | Loopback proxy (`new`) | New proxy route | Request: bootstrap token (header/body, never query). Response: `{csrf_token}` + `Set-Cookie: sftpsync_session=…; HttpOnly; SameSite=Strict; Path=/`. 401 on invalid/used token. | Consume single-use 256-bit token; no-store; never log token; validate `Host` and loopback `Origin`; exempt from session cookie/CSRF because none exists yet. |
| Restore CSRF after reload | `GET /api/session` | Loopback proxy (`new`) | New proxy route | Cookie-authenticated; response `{csrf_token}`; 401 if no valid cookie/session. | HttpOnly cookie only; no secrets; no-store. |
| Dashboard list / SSE polling | `GET /api/jobs` (and `GET /api/events?topic=jobs` SSE) | Daemon `GET /jobs` (`newMux`, same via proxy) | Existing daemon endpoint, proxied | Response 200 `[]JobResponse` (`id`, `name`, `config_path`, `added_at`, `local_path`, `status` with all `StatusResponse` fields). `GET /api/events` pushes full `JobResponse[]` snapshots at adaptive cadence (1s active / 30s idle). | Cookie read; Host check; loopback only; `Cache-Control: no-store`. |
| Job detail load | `GET /api/jobs/{id}` | Daemon `GET /jobs/{id}` | Existing daemon endpoint, proxied | 200 `JobResponse`; 404 plain text `job not found`. | Same as above. |
| Job card host/remote + edit prefill | `GET /api/jobs/{id}/config` | Loopback proxy reads `config_path` from daemon job (`new`) | New proxy route | Response sanitized JSON: `name`, `sftp:{host,port,user,remote_path,auth_method,key_path,password_file,password_keychain,passphrase_file,passphrase_keychain,remote_path}`, `local_path`, `sync:{interval,workers,extensions,folder_structure,collision_policy,max_attempts,verify,group_sidecars,max_bytes_per_sec,quiet_hours}`, `warnings[]`, `has_plaintext_password`. Never include secret file contents, key material, env values, or plaintext password. | Read-only; cookie; Host check; redact/omit secrets and plaintext `password`; config `0600` read server-side; 404 unknown job; 500 read/parse failure. |
| Create new config (wizard save step 1/2) | `POST /api/configs` | Loopback proxy builds YAML and writes `<config dir>/<slug>.yaml` (`new`) | New proxy route | Request structured non-secret config JSON (no plaintext `password`); `overwrite` flag optional. Response `{config_path}` 201; 400 validation error (from `config.Load` / form validation); 409 if exists without overwrite. | Reject plaintext password field at boundary; write dir `0700`, temp `0600` then rename; path confined to `~/.config/sftpsync/jobs/`; avoid logging secret values; size limits; CSRF/Origin. |
| Add job to daemon | `POST /api/jobs` | Daemon `POST /jobs` | Existing daemon endpoint, proxied | Request `{"config_path": "/abs/path"}`; 201 `JobResponse`; 400 invalid JSON/missing; 500 load/start/registry failure. | Proxy verifies absolute path exists and is under config dir (or previously created by this session); cookie + CSRF + Origin; no arbitrary file/symlink traversal outside allowed config dir. |
| Pause job | `POST /api/jobs/{id}/pause` | Daemon `POST /jobs/{id}/pause` | Existing daemon endpoint, proxied | 202 `JobResponse`; 404 unknown; 500 registry persist failure (daemon rolls back paused state). | Cookie + CSRF + Origin; state-changing audit; error text passed through. |
| Resume job | `POST /api/jobs/{id}/resume` | Daemon `POST /jobs/{id}/resume` | Existing daemon endpoint, proxied | 202 `JobResponse`; 404; 500 persist rollback. Triggers immediate scan (quiet hours gate applies). | Same. |
| Sync Now | `POST /api/jobs/{id}/sync` | Daemon `POST /jobs/{id}/sync` | Existing daemon endpoint, proxied | 202 `JobResponse`; 404; coalesced by syncer. | Same; UI disables while paused. |
| Reload config from disk | `POST /api/jobs/{id}/reload` | Daemon `POST /jobs/{id}/reload` | Existing daemon endpoint, proxied | 200 `JobResponse`; 400 `invalid config` (old job untouched); 404; 500 start/registry failure. | Same; read config file via daemon `0600` path; no secret values returned. |
| Save edited config | `PUT /api/jobs/{id}/config` | Daemon `PUT /jobs/{id}/config` | Existing daemon endpoint, proxied | Request raw YAML `Content-Type: application/x-yaml`, body <= 1 MiB (`maxConfigBody`); 200 `JobResponse` after atomic replace + reload; 400 empty/too large/invalid config (old config restored); 404; 500 restore/reload failure. Preserves job ID, manifest, `added_at`, paused state. | Cookie + CSRF + Origin; reject plaintext password or preserve server-side redaction; proxy size cap; temp file `0600`; never return YAML/secret contents in response. |
| Remove job | `DELETE /api/jobs/{id}` | Daemon `DELETE /jobs/{id}` | Existing daemon endpoint, proxied | 204 No Content; non-204 currently maps removal errors to 404 with plain-text error body (UI shows body and refreshes list). | Cookie + CSRF + Origin; confirm modal; never automatic bulk delete. |
| Open destination folder | `POST /api/jobs/{id}/open-destination` | Loopback proxy (`new`) | New proxy route | Looks up job `local_path` (via daemon `GET /jobs/{id}` or job config); response 200 `{opened:true}` or 204; 400 missing/non-absolute path; 404 unknown job; 500 opener failure. | **Strict argv execution, no shell**: `exec.Command("open", path)` on macOS / `exec.Command("xdg-open", path)` on Linux; path comes from job config/daemon, never from request body; reject non-absolute paths; no URL/file scheme injection; CSRF + Origin. |
| Test connection / dry-run preview | `POST /api/test` | Loopback proxy (`new`) using `syncer.NewDryRunner().DryRun` | New proxy route | Request structured non-secret config JSON (same schema as wizard; reject plaintext `password`). Response mirrors `testOutput`/`DryRunResult`: `ok`, `valid`, `config_path` (temp/empty), `name`, `connected`, `remote_files`, `eligible_files`, `eligible_bytes`, `sample[]` (`path`,`size`, max 10), `destination_path`, `destination_writable`, `free_bytes`, `free_space_known`, `free_space_sufficient`, `warnings[]`, `error`. | Temp config `0600` + delete; never modify destination; request timeout/cancel; no secret values returned; CSRF + Origin; body size limit. |
| Visual doctor checklist | `GET /api/doctor` | Loopback proxy (`new`) reusing `runDoctorChecks` | New proxy route | Response `{ok, version, checks:[{name, status, detail, fix}]}` with 9 check names; 200 always (even when `ok:false`); local checks run even if daemon down. | Read-only; cookie + Host; no secrets (`Config.Warnings()` is value-free); no arbitrary paths from query. |
| Logs snapshot and live tail | `GET /api/logs?job=&level=&lines=&follow=` and `GET /api/events?topic=logs&job=&level=` | Loopback proxy (`new`) reading `logfile.DefaultPath()` | New proxy route | Response lines/text events; filters match `logfile.matchesJob` (JSON `job_id` or text `job_id=<id>`/`job <id>`); `lines` default 100, capped (e.g. 5000); follow handles truncation/rotation reset offset; level parsed from text/JSON. | Read only daemon log path (`~/.local/share/sftpsync/sftpsyncd.log` + `.1`); cookie + Host (SSE) / CSRF only for state changes; never expose config/secrets; don't log cookies/tokens; cap output. |
| Job transfer history | `GET /api/jobs/{id}/history` (proposed daemon route) | Dependency **#51** | Not built | Proposed bounded JSONL-backed response: `{items:[{time,path,outcome,bytes,error?}], next_cursor?}`; outcome filter `outcome=imported|renamed|skipped|failed`, `limit`, `before`; UI filters client-side or query. | Cookie + Host; path/error text only; no secrets; bounded page size. |
| Global Activity view | `GET /api/activity` | Loopback proxy (`new`) aggregating #51 history | Pending #51 | Proposed aggregate of per-job history with `job`, `outcome`, `before`, `limit` query params; same outcome vocabulary. | Cookie + Host; bounded; no secrets. |
| Daemon shutdown | *not exposed* | Daemon `POST /shutdown` exists (`newMux`) | Existing daemon endpoint, intentionally omitted | — | Never expose through loopback UI proxy; shutdown stays CLI/manual only. |

Contract field reference (current code, exact field names):

```json
{
  "id": "abc12345",
  "name": "Sony A7IV",
  "config_path": "/home/me/.config/sftpsync/jobs/sony-a7iv.yaml",
  "added_at": "2024-06-15T12:00:00Z",
  "local_path": "/home/me/Pictures/sftp-sync",
  "status": {
    "phase": "downloading",
    "paused": false,
    "paused_by_schedule": false,
    "last_sync": "2024-06-15T12:00:05Z",
    "last_successful_sync": "2024-06-15T11:00:05Z",
    "files_total": 64,
    "pending": 46,
    "eligible_files": 64,
    "batch_total": 64,
    "completed": 18,
    "failed": 0,
    "skipped": 0,
    "remaining": 46,
    "bytes_total": 5242880,
    "bytes_completed": 1468006,
    "current_file": "/photos/IMG_0042.CR3",
    "current_file_bytes_total": 3250585,
    "current_file_bytes_completed": 921600,
    "started_at": "2024-06-15T12:00:05Z",
    "last_error": ""
  }
}
```

Notes on omissions/sentinels:

- `name`, `local_path`, `paused_by_schedule`, `last_error`, and `started_at` have
  `omitempty`; error-free jobs omit `last_error`; scheduled-pause is only present
  when true. `JobResponse.name` is populated by `toResponse()` via `DisplayName()`
  (config `name` → config filename stem → job ID).
- Zero timestamps should be treated as "never" regardless of whether the encoder
  omits or emits them; `time.Time` is a struct, so callers should not depend on
  omission.
- `phase` values are strictly `idle`, `scanning`, `downloading`, `paused`,
  `error`; `paused` can be true while `phase` is still `scanning`/`downloading`
  during drain (`humanize.Phase` shows `phase (paused)`). `paused_by_schedule`
  marks quiet-hours holding and is independent of manual `paused`.
- There is **no** server-side throughput, ETA, history, aggregate, config-content,
  doctor, log, or open-folder endpoint today; those are computed in the UI or
  provided by the new loopback proxy routes / #51.

Pending dependency contracts:

- **#51**: `GET /jobs/{id}/history` (daemon) + persistence; outcome set must
  include `imported`, `renamed`, `skipped`, `failed`. The UI must not fake this
  endpoint before it is implemented.
- **#47**: `sync.include`/`sync.exclude` globs are not in `config.Config` at this
  baseline (only `sync.extensions`). Keep wizard fields hidden/disabled until the
  config fields and validation land, so saving never emits unsupported keys.
- **#42/#44** already provide CLI `test` dry-run output and daemon reload/config
  endpoints; the wizard reuses their semantics rather than new daemon mutations.

## 5. Accessibility, Error States & Implementation Breakdown

### 5.1 Accessibility

- **Keyboard**: skip link to `#main`; all nav/actions are native links/buttons; no
  click-only `<div>` controls; logical DOM order matches visual order; focus moves
  to the page heading on route change (`tabindex="-1"` heading, announced);
  drawers/modals trap focus, close on `Escape`, and restore focus to the trigger.
- **Wizard**: each step is a `<fieldset>` with `<legend>`; labels/inputs use
  explicit `for`/`id`; validation shows an error summary at the top with links to
  fields plus inline error text via `aria-describedby` and `aria-invalid="true"`;
  Back/Next/Save are buttons with descriptive labels; no step is skipped by
  keyboard interaction.
- **ARIA**: progress bars use `role="progressbar"` with `aria-valuemin`,
  `aria-valuemax`, `aria-valuenow` (only when total known) and accessible text
  fallback; status badges include visible text and icons (`aria-hidden="true"` on
  decorative icons); copy buttons announce "Copied" via an `aria-live="polite"`
  status; live job updates go into a throttled polite live region (avoid flooding
  screen readers every tick); errors use `role="alert"`; tables have `<caption>`
  and `<th scope="col">`; filters are labelled fieldsets.
- **Contrast & motion**: WCAG AA text contrast (>= 4.5:1) and UI contrast
  (>= 3:1) in both light and dark schemes using CSS custom properties; visible
  `:focus-visible` outline; honour `@media (prefers-reduced-motion: reduce)` by
  disabling transitions/pulses; no colour-only state (error/warn/ok have text +
  icon); minimum touch target ~44px.
- **Theme**: light default with `@media (prefers-color-scheme: dark)` variable
  overrides; no theme flash by setting base variables before first paint; if a
  manual toggle is added later, persist only the preference (never secrets).
- **Zoom/reflow**: no fixed-width tables that force horizontal scroll at 320px;
  allow wrapping for paths/errors; WCAG resize-text and `lang="en"` on `<html>`.

### 5.2 Error and resilience states

- **Daemon down/unreachable** (Unix socket missing, permission denied, connection
  refused): persistent banner at top of every view: "Cannot reach sftpsyncd
  (socket `~/.local/share/sftpsync/daemon.sock`). Start the daemon and retry." with
  Retry button; existing local views (doctor local checks, logs) still load;
  actions disabled until reachable. Do not show a misleading "empty jobs" state as
  if the daemon had no jobs.
- **Session missing/expired** (401 from `/api/session` or any `/api/*`): full-page
  notice with instruction "Re-open the URL printed by `sftpsync ui`" (token
  handoff is single-use per process); do not retry in a loop.
- **CSRF/Origin rejected** (403): show "Session validation failed; reload from the
  `sftpsync ui` URL" and do not retry writes automatically.
- **Job removed/404**: toast or inline notice "Job no longer exists", remove card,
  navigate back to Dashboard from detail.
- **Invalid config on save/reload** (400): show the daemon's plain-text validation
  message verbatim in an error summary; keep unsaved form values intact; do not
  navigate away; on edit, explain old config/running job are untouched.
- **Persist failure on pause/resume** (500): show the daemon error; refresh card
  from server (runtime state was rolled back) rather than assuming the toggle
  stuck.
- **Dry-run failures**: `connected:false` or `error` shows alert plus warning
  list; allow returning to earlier steps or saving after explicit confirmation
  (mirroring `init`'s "Save anyway?"), but never silently discard warnings.
- **SSE disconnected**: show subtle "Live updates paused — polling" status and
  keep polling; reconnect with backoff; on reconnect refresh full snapshot.
- **Log rotation/truncate**: reset tail offset and show a "log rotated" marker
  (matching `logfile.Run` size < offset behaviour); log file missing is a warning
  empty state, not a crash.
- **Empty states**: no jobs (onboarding CTA), no logs yet, no history yet, no
  warnings/failures in doctor; each states what to do next.
- **Offline assets**: all assets embedded and same-origin; no external requests; if
  a proxy response fails, show the raw status and error text with Retry.

### 5.3 Implementation handoff checklist

**#54 — Embedded server, auth, proxy, shell**
- [ ] Add `sftpsync ui` command to `cmd/sftpsync/main.go` usage/dispatch;
  flags `--port`, `--no-open`; default port `0`; graceful shutdown on SIGINT/SIGTERM;
  print URL with bootstrap token fragment; open browser via argv (`open`/`xdg-open`),
  never shell.
- [ ] Add `internal/webui` with `go:embed` assets and static server; no Node build;
  CSP/security headers; loopback `127.0.0.1` only; Host validation.
- [ ] Implement bootstrap token (`crypto/rand`), `POST/GET /api/session`,
  `HttpOnly; SameSite=Strict` cookie, per-session CSRF token, Origin + CSRF checks
  on all state-changing routes; tests for 401/403 (Origin/CSRF/Host/token reuse).
- [ ] Implement allowlisted daemon proxy routes for `GET/POST /jobs` (note POST
  config path validation), `GET/DELETE /jobs/{id}`, `sync/pause/resume/reload`,
  `PUT /jobs/{id}/config`; pass through daemon status/text errors; never expose
  `POST /shutdown`.
- [ ] Implement new loopback routes: `GET /api/jobs/{id}/config` (redacted),
  `POST /api/configs` (0600 YAML creation), `POST /api/test` (dry-run temp 0600),
  `GET /api/doctor`, `GET /api/logs`, `GET /api/events` (SSE jobs/logs at adaptive
  1s/30s), `POST /api/jobs/{id}/open-destination` (argv-only).
- [ ] Extract/reuse doctor checks and logfile helpers rather than duplicating logic;
  tests for redaction (no secret values), path confinement, size caps, method
  allowlist, open-destination argv/no-shell.
- [ ] Shell layout: sidebar/top-bar responsive nav, hash router, light/dark CSS
  custom properties, skip link, daemon-down/auth banners, no external resources.

**#55 — Dashboard and Job Detail**
- [ ] Job cards from `JobResponse` exact fields (`id`, `name`, `config_path`,
  `added_at`, `local_path`, `status.*`); fetch sanitized host/remote summary via
  `GET /api/jobs/{id}/config`.
- [ ] Aggregate header (jobs, active, errors, aggregate bytes/progress, computed
  throughput/ETA); adaptive SSE/polling via `/api/events` with polling fallback;
  local speed/ETA calculation with reset handling and `—` fallbacks.
- [ ] Phase/schedule badges (`phase`, `paused`, `paused_by_schedule`, drain state
  `phase (paused)`), file/byte progress bars using `humanize` rules (clamped, no
  division by zero), current file/per-file progress, last success, copyable error
  banner.
- [ ] Card/detail controls: Pause/Resume/Sync Now/Open Destination/Edit/Remove +
  Reload on detail; confirm modal for remove; disabled states and error handling;
  empty dashboard onboarding CTA.
- [ ] Job Detail live metrics, full error banner, history table shell with outcome
  filters (`imported`, `renamed`, `skipped`, `failed`) and clear #51 empty state.
- [ ] Accessibility: keyboard, ARIA progress/badges/live region, dark mode
  contrast, reduced motion; headless Chrome checks for both themes and mobile
  width.

**#56 — Add/Edit Job Wizard**
- [ ] Four-step wizard with fieldset/legend, validation rules from
  `internal/config/config.go`: required `sftp.host`/`sftp.user`/`sftp.remote_path`/
  `local_path`; auth-method exclusivity (`password_file` vs `password_keychain`,
  passphrase exclusivity); port 1–65535; `folder_structure` enum; `collision_policy`
  enum; `verify` enum; `interval > 0`; `workers` default 4; `max_attempts` 1–10;
  `max_bytes_per_sec >= 0`; quiet hours `HH:MM`/start != end/IANA timezone default
  UTC; `group_sidecars` default true.
- [ ] Never accept or display plaintext password; auth choices ssh-agent, key
  (`key_path` + optional passphrase reference), keychain (`password_keychain`),
  password_file (`password_file`). Legacy plaintext password warning blocks save
  with actionable fix.
- [ ] Step 2 includes remote/local, folder_structure, group_sidecars,
  extensions presets (mirror `init.go`), collision_policy, verify; include/exclude
  fields gated behind `#47` (do not emit unsupported keys).
- [ ] Step 3 includes interval, workers, max_attempts, max_bytes_per_sec, quiet
  hours start/end/timezone; explain `paused_by_schedule`.
- [ ] Step 4 `POST /api/test` dry-run panel showing exact `DryRunResult` fields
  (`connected`, `remote_files`, `eligible_files`, `eligible_bytes`, `sample`
  path+size, destination path/writable, free bytes/known/sufficient, warnings,
  error) and derived excluded count = `remote_files - eligible_files`; save paths: new config `0600` + `POST /jobs` (`{"config_path"}`), edit
  `PUT /jobs/{id}/config` preserving ID/manifest/`added_at`/paused; daemon-unreachable
  fallback message with `sftpsync add <path>`.
- [ ] Tests for form-to-YAML mapping, secret redaction/preservation, validation
  error mapping, atomic 0600 write, edit reload with stub daemon; headless Chrome
  wizard walkthrough.

**#57 — Activity History, Logs Viewer, Diagnostics**
- [ ] Logs viewer: job filter (dropdown from jobs, matching `logfile` semantics),
  level filter, text/JSON auto-detection and pretty expansion, initial 100 lines,
  follow/live-tail with rotation reset, pause-scroll buffer, copy line/snippet,
  missing-log empty state; note syncer plain `log.Printf` lines lack job IDs.
- [ ] Diagnostics: `GET /api/doctor` checklist with `name`/`status`/`detail`/`fix`,
  ok/warn/fail badges (text + icon), summary counts, version, refresh, copyable
  fix commands; read-only.
- [ ] Activity history: only after `#51`; consume `GET /jobs/{id}/history` (or
  proxy `/api/activity`) with outcome filters `imported`/`renamed`/`skipped`/
  `failed`, search, pagination; dependency notice before then.
- [ ] Wire Job Detail history tab and `View logs for this job` link
  (`#/logs?job=:id`); keyboard/ARIA/contrast/reduced-motion checks and headless
  Chrome tests for logs pause-scroll, doctor states, and history empty/loaded.

---

### Verification notes for this design

- Existing daemon routes verified against `internal/daemon/api.go` (`newMux`):
  `GET /jobs`, `POST /jobs`, `GET /jobs/{id}`, `DELETE /jobs/{id}`,
  `POST /jobs/{id}/sync|pause|resume|reload`, `PUT /jobs/{id}/config`,
  `POST /shutdown` (not exposed by UI).
- Existing response fields verified against `internal/daemon/job.go`
  (`JobResponse`, `StatusResponse`) and `internal/syncer/syncer.go` phases/status.
- Dry-run fields verified against `internal/syncer/dryrun.go` and CLI wrapper in
  `cmd/sftpsync/check.go`.
- Doctor checks/statuses/JSON shape verified against `cmd/sftpsync/doctor.go`.
- Log path/rotation/filter semantics verified against `internal/logfile/logfile.go`
  and `internal/logfile/tail.go`.
- Config field names/defaults/validation verified against `internal/config/config.go`
  and wizard write conventions against `cmd/sftpsync/init.go`.
- History (`#51`) and include/exclude globs (`#47`) are explicitly marked pending;
  no endpoint or config field is claimed to exist before those issues land.

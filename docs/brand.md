# sftpsync brand identity

Source of truth for product positioning, voice, visual identity, and launch copy.
Consumers: `#54` local Web UI, `#61` static landing page, `#64` README and
community files.

## 1. Positioning

**One-line positioning statement**

> The local-first SFTP photo sync daemon: pulls new shots from cameras, phones,
> and NAS onto your own disk — atomically and sorted by capture date.

**Elevator pitch (3 sentences)**

> sftpsync is a lightweight Go daemon that watches your SFTP sources and pulls
> new photos down to a local folder you control. Every file lands atomically, is
> verified against what the server is offering, and can be organised by EXIF
> capture date with RAW and JPEG kept together. Run it from the CLI, a macOS
> menu-bar app, or a local-only Web UI — no cloud account, no port forwarding,
> no telemetry.

**Product pillars**

| Pillar | Promise | Proof points |
| --- | --- | --- |
| Safety & integrity | Nothing partial, nothing overwritten by accident. | Temp-file + atomic rename; mtime/size manifest with optional SHA-256 verification; retries with backoff; free-space check; host-key verification against `known_hosts`. |
| Photo-native organisation | Folders that make sense for photos, not generic files. | EXIF `DateTimeOriginal` folder structures (`year`, `year_month`, `year_month_day`); RAW+JPEG, Live Photos, and sidecars grouped together; collision policy (`rename`/`skip`/`error`); extension filters. |
| Local-first security | Your files and credentials stay on your machine. | Unix socket only (`0600`), no TCP listener; local-only loopback Web UI; password file/keychain/ssh-agent auth references; no telemetry or external assets. |
| Effortless ops | Quiet when it should be, visible when you need it. | Multiple independent jobs; durable pause/resume; on-demand sync; live phase/file/byte progress in CLI, menu bar, and Web UI; bandwidth cap and quiet hours. |

## 2. Target personas

### 2.1 The photographer pulling from camera, phone, or NAS

- **Pain points:** Originals are scattered across an SD-card upload box, a phone
  backup, and a NAS; ad-hoc `rsync`/`scp` scripts leave partial files and pile
  RAW+JPEG and sidecars into flat folders; knowing whether last night's import
  actually finished means checking manually.
- **Value proposition:** Point one YAML job at each SFTP source and get new
  originals on the editing machine or NAS, sorted by capture date, with RAW and
  JPEG kept side by side and every file committed atomically.
- **Copy snippet:** "Import once, find it forever. New shots land in
  `2024/06/15/`, with `IMG_1234.CR3` and `IMG_1234.JPG` together."

### 2.2 The self-hoster / homelabber

- **Pain points:** Several remote sources with different credentials and
  schedules; cron+rsync jobs fail silently; restarting a machine loses job state
  or duplicate downloads; there is no quick way to see what is running.
- **Value proposition:** One small daemon managing multiple independent jobs,
  each with its own interval, quiet hours, bandwidth cap, and persisted paused
  state. Status is available from the CLI, the macOS menu bar, and a local-only
  Web UI, and survives restarts.
- **Copy snippet:** "One daemon, as many jobs as you need. Pause a job over
  lunch, resume it after — and it stays paused across restarts."

### 2.3 The local-first / privacy backup enthusiast

- **Pain points:** Cloud sync subscriptions are opaque about what leaves the
  machine; interrupted downloads can corrupt a backup; opening a web dashboard
  often means exposing a port or trusting a hosted service.
- **Value proposition:** The only outbound connection is to the SFTP server you
  configured. The daemon listens on a `0600` Unix socket, the Web UI binds to
  `127.0.0.1` only, and every transfer is verified, retried, and written
  atomically on your own disk.
- **Copy snippet:** "No account, no cloud, no open ports. Just your server,
  your disk, and files that are checked before they are committed."

## 3. Voice & tone

- **Calm.** State what the product does and what happened. No urgency, no
  exclamation marks.
- **Trustworthy.** Be concrete about safety: "written to a temp file, then
  renamed", not "bulletproof". Never promise more than the code enforces.
- **Concise.** Short sentences, plain words, one idea per line. Prefer
  "downloads new photos" to "orchestrates asset ingestion".
- **Quietly technical.** Use the real terms when they help (`SFTP`, `EXIF`,
  `SHA-256`, `YAML`, `Unix socket`), explain them when they don't.
- **No hype words.** Avoid "blazing", "revolutionary", "magic", "seamless",
  "supercharge", "unlock", "game-changer", "next-generation", "effortless" (as
  an adjective in marketing copy), "simply", "just". No emoji in product copy
  or docs headings.
- **Errors and empty states:** say what happened, why if known, and the next
  command or action. Never blame the user.
- **Casing:** sentence case for headings, buttons, labels, and notifications.
  Lowercase `sftpsync` and its commands (`sftpsyncd` is the daemon binary).
  Product names are written plainly: macOS, GitHub, SFTP, YAML.

## 4. Color palette

A calm, photo-darkroom palette: deep ink, paper-light neutrals, a trustworthy
teal primary, and a single warm amber accent for attention.

### 4.1 Tokens

CSS custom properties, ready for `#54` Web UI and `#61` landing page. The Web UI
uses the light values by default and overrides them under
`@media (prefers-color-scheme: dark)`.

```css
:root {
  --brand-bg: #F8FAFC;
  --brand-surface: #FFFFFF;
  --brand-surface-alt: #F1F5F9;
  --brand-border: #E2E8F0;
  --brand-ink: #0F172A;
  --brand-muted: #475569;
  --brand-primary: #0F766E;
  --brand-primary-hover: #115E59;
  --brand-on-primary: #FFFFFF;
  --brand-accent: #B45309;
  --brand-on-accent: #FFFFFF;
  --brand-success: #15803D;
  --brand-warning: #B45309;
  --brand-danger: #B91C1C;
  --brand-focus: #0F766E;
  --brand-tile: #0F766E;
}

@media (prefers-color-scheme: dark) {
  :root {
    --brand-bg: #0B1220;
    --brand-surface: #131C2B;
    --brand-surface-alt: #1A2538;
    --brand-border: #263449;
    --brand-ink: #E6EDF7;
    --brand-muted: #9FB0C7;
    --brand-primary: #2DD4BF;
    --brand-primary-hover: #5EEAD4;
    --brand-on-primary: #042F2E;
    --brand-accent: #FBBF24;
    --brand-on-accent: #451A03;
    --brand-success: #4ADE80;
    --brand-warning: #FBBF24;
    --brand-danger: #F87171;
    --brand-focus: #2DD4BF;
    --brand-tile: #0F766E;
  }
}
```

### 4.2 Contrast checks (WCAG AA)

All text and accent pairs used in the UI, site, and SVGs meet AA (`>= 4.5:1`
for normal text). Ratios measured with the WCAG 2.1 relative-luminance formula.

| Scheme | Pair | Ratio | AA |
| --- | --- | --- | --- |
| Light | `--brand-ink #0F172A` on `--brand-bg #F8FAFC` | 17.06:1 | Pass AAA |
| Light | `--brand-ink #0F172A` on `--brand-surface #FFFFFF` | 17.85:1 | Pass AAA |
| Light | `--brand-muted #475569` on `--brand-bg #F8FAFC` | 7.24:1 | Pass AAA |
| Light | `--brand-muted #475569` on `--brand-surface #FFFFFF` | 7.58:1 | Pass AAA |
| Light | `--brand-primary #0F766E` on `--brand-bg #F8FAFC` | 5.23:1 | Pass AA |
| Light | `--brand-primary #0F766E` on `--brand-surface #FFFFFF` | 5.47:1 | Pass AA |
| Light | `--brand-on-primary #FFFFFF` on `--brand-primary #0F766E` | 5.47:1 | Pass AA |
| Light | `--brand-accent #B45309` on `--brand-bg #F8FAFC` | 4.80:1 | Pass AA |
| Light | `--brand-accent #B45309` on `--brand-surface #FFFFFF` | 5.02:1 | Pass AA |
| Light | `--brand-on-accent #FFFFFF` on `--brand-accent #B45309` | 5.02:1 | Pass AA |
| Light | `--brand-danger #B91C1C` on `#FFFFFF` | 6.47:1 | Pass AA |
| Light | `--brand-success #15803D` on `#FFFFFF` | 5.02:1 | Pass AA |
| Dark | `--brand-ink #E6EDF7` on `--brand-bg #0B1220` | 15.89:1 | Pass AAA |
| Dark | `--brand-ink #E6EDF7` on `--brand-surface #131C2B` | 14.50:1 | Pass AAA |
| Dark | `--brand-muted #9FB0C7` on `--brand-bg #0B1220` | 8.48:1 | Pass AAA |
| Dark | `--brand-muted #9FB0C7` on `--brand-surface #131C2B` | 7.74:1 | Pass AAA |
| Dark | `--brand-primary #2DD4BF` on `--brand-bg #0B1220` | 10.06:1 | Pass AAA |
| Dark | `--brand-primary #2DD4BF` on `--brand-surface #131C2B` | 9.18:1 | Pass AAA |
| Dark | `--brand-on-primary #042F2E` on `--brand-primary #2DD4BF` | 7.77:1 | Pass AAA |
| Dark | `--brand-accent #FBBF24` on `--brand-bg #0B1220` | 11.22:1 | Pass AAA |
| Dark | `--brand-accent #FBBF24` on `--brand-surface #131C2B` | 10.24:1 | Pass AAA |
| Dark | `--brand-on-accent #451A03` on `--brand-accent #FBBF24` | 8.97:1 | Pass AAA |
| Dark | `--brand-danger #F87171` on `--brand-surface #131C2B` | 6.18:1 | Pass AA |
| Dark | `--brand-success #4ADE80` on `--brand-surface #131C2B` | 9.81:1 | Pass AAA |

Non-text UI boundaries (inputs, focus rings) use `--brand-primary` or
`--brand-border` with at least `3:1` against the adjacent surface. Never use
color alone for status: pair it with text and an icon.

### 4.3 Palette roles

- **Teal (`--brand-primary`, mark tile `#0F766E`)** — brand anchor, links,
  primary buttons, focus rings.
- **Deep ink / dark navy (`#0B1220`)** — dark-mode background and OG card base.
- **Paper neutral (`#F8FAFC` / `#FFFFFF`)** — light-mode background and cards.
- **Amber (`--brand-accent`)** — sparing attention accent for warnings and
  callouts, never a second primary.
- **Status colors** — green success, amber warning, red danger; always with
  text/icon.

## 5. Typography

Zero external font requests, zero CDNs — the product and site must work offline
and stay compatible with the Web UI CSP (`font-src 'self'`). Use the platform's
own fonts through system stacks.

```css
:root {
  --font-sans: ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont,
    "Segoe UI", Roboto, "Helvetica Neue", Arial, sans-serif;
  --font-mono: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas,
    "Liberation Mono", "Courier New", monospace;
}
```

- **Headings:** `--font-sans`, weight `600`–`700`, tight tracking
  (`-0.02em` to `-0.01em`), sentence case.
- **Body:** `--font-sans`, weight `400`, line-height `1.5`–`1.65`, max measure
  ~70 characters.
- **Code, paths, commands, job IDs, logs:** `--font-mono`, slightly smaller
  (`0.9em`), with `overflow-wrap: anywhere` for long paths.
- **Scale (Web UI and site):** 12 / 14 / 16 / 18 / 24 / 32 / 48 px; base 16 px.
  Light/dark both use the same scale.
- **Wordmark:** lowercase `sftpsync`, system sans, weight `600`, tracking
  `-0.02em`. It is drawn in `logo.svg` with the system stack above so it matches
  surrounding UI without shipping a font file.

## 6. Logo & asset usage

All assets live in `docs/brand/` and are original, hand-built SVGs: no embedded
raster images, no external fonts, no external references.

| File | Description | Intended use |
| --- | --- | --- |
| `logo.svg` | Horizontal lockup: teal rounded-square mark + `sftpsync` wordmark (`viewBox="0 0 260 64"`). Light wordmark default with `@media (prefers-color-scheme: dark)` override to dark-mode ink. | README header, landing-page nav, docs header, social cards. |
| `logo-mark.svg` | Square icon mark only (`viewBox="0 0 64 64"`): white photo frame with a downward sync arrow on a teal tile. Self-contained, works on light and dark backgrounds. | Favicon (`16`/`32`), app icon base (export `512`/`1024` PNG), Apple touch icon, README badge, avatar. |
| `og-card.svg` | 1200×630 Open Graph social preview card (`viewBox="0 0 1200 630"`): mark, title, one-liner, and feature chips on dark navy with subtle teal glow. | Source for the `og:image`/`twitter:image` PNG used by `#61` and README social preview. |

**Usage rules**

- Keep clearspace around the lockup of at least half the mark tile (≥ 32px at
  the 64px lockup height); clearspace around the mark alone is one quarter of
  the tile.
- Minimum sizes: lockup height `24px`; mark `16px` (favicon). Below `24px`,
  use the mark only.
- Do not stretch, rotate, recolor the teal tile, add gradients/shadows/outlines,
  or place the white mark on a light background without the teal tile.
- On dark surfaces use `logo.svg` with its dark-mode CSS active, or the mark
  beside HTML text set in `--brand-ink`; never hand-edit the SVG's colors.
- Mark motif: a rounded photo frame with a downward sync arrow — photo-native
  (frame), sync-native (arrow), and geometric enough to stay legible as a 16px
  favicon.
- **Open Graph note:** most social scrapers do not render SVG `og:image`. Render
  `og-card.svg` to a 1200×630 PNG (`docs/brand/og-card.png` or the site's
  static path) for meta tags; keep the SVG as the editable source.
- Web UI favicon can serve `logo-mark.svg` directly (`image/svg+xml`) with the
  cookie-session CSP unchanged (same-origin static asset).

## 7. Copy deck

### 7.1 Landing page (`#61`)

**Hero**

- Eyebrow: `Local-first SFTP photo sync`
- H1: `Your photos, synced home.`
- Subhead: `sftpsync pulls new shots from cameras, phones, and NAS onto your own disk — atomically, sorted by capture date, and entirely under your control.`
- Primary CTA: `Install sftpsync`
- Secondary CTA: `Read the docs`
- Install command (monospace): `curl -fsSL https://raw.githubusercontent.com/r1chjames/sftp-sync/main/install.sh | bash`

**How it works (3 steps)**

1. **Point it at your source.** Add one small YAML job with your SFTP host,
   remote path, and local destination. Password file, key, ssh-agent, or OS
   keychain — your choice.
2. **Let it scan and download.** sftpsync polls on your interval, downloads with
   bounded workers, verifies each file, and commits it with an atomic rename.
3. **Find your photos organised.** Originals land sorted by EXIF capture date,
   with RAW, JPEG, Live Photos, and sidecars kept together.

**Feature bullets**

- **Atomic writes, always.** Every file is written to a temporary name and
  renamed into place — no half-finished originals in your library.
- **EXIF-aware folders.** Organise by year, month, or day using
  `DateTimeOriginal`, falling back to the remote folder when EXIF is missing.
- **RAW + JPEG stay together.** Sidecars and same-name files from a remote
  folder are grouped into one dated folder.
- **Verify what you have.** Size-based verification by default, optional
  SHA-256 comparison for files you cannot afford to re-download.
- **Multiple independent jobs.** Each source has its own config, interval,
  extension filters, collision policy, bandwidth cap, and quiet hours.
- **Pause and resume, durably.** Pausing stops new work without corrupting
  in-flight downloads, and the paused state survives daemon restarts.
- **See everything live.** Phase, file and byte progress, current file, last
  success, and errors in the CLI, macOS menu bar, or local Web UI.
- **Local-first security.** Unix socket only (`0600`), loopback-only Web UI,
  SSH host-key checks, and no cloud account or telemetry.
- **Runs quietly on macOS and Linux.** One Go daemon (`sftpsyncd`), one CLI
  (`sftpsync`), install script or `go build`.

**FAQ headlines**

- `Is my data sent to the cloud?` — No. The only outbound connection is to the
  SFTP server you configure; the Web UI listens on `127.0.0.1` only.
- `Does sftpsync delete files on the remote server?` — No. It downloads; remote
  files are untouched.
- `What happens if a download is interrupted?` — Partial temp files are never
  committed; failed transfers retry with backoff.
- `Where do my photos end up?` — In the `local_path` you choose, optionally
  organised by EXIF capture date.
- `Can I sync from more than one camera or server?` — Yes. Add one job per
  source; jobs run and pause independently.
- `Which platforms are supported?` — macOS and Linux. The menu-bar app is macOS;
  the CLI and daemon run on both.
- `Can I keep RAW and JPEG together?` — Yes, sidecar grouping keeps same-stem
  files from a folder in the same dated folder.
- `Does it need a special server setup?` — No. Any SSH/SFTP server works; no
  push agent or extra service on the remote side.

### 7.2 README header (`#64`)

```markdown
# sftpsync

<img src="docs/brand/logo.svg" alt="sftpsync" width="260">

**Your photos, synced home.** A local-first SFTP photo sync daemon that pulls new
shots from cameras, phones, and NAS onto your own disk — atomically, sorted by
EXIF capture date, with no cloud account or open ports.
```

Badge/label suggestions: `Go`, `macOS + Linux`, `local-first`, `license`.

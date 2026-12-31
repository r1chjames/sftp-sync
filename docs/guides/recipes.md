# Job recipes

Each recipe is a complete job config. Save it under
`~/.config/sftpsync/jobs/<name>.yaml` with mode `0600`, then check it and add
it:

```bash
sftpsync validate ~/.config/sftpsync/jobs/<name>.yaml
sftpsync test ~/.config/sftpsync/jobs/<name>.yaml
sftpsync add ~/.config/sftpsync/jobs/<name>.yaml
```

The recipes use credential references (`key_path`, `password_file`, or
`password_keychain`) rather than a plaintext password. See
[SSH and credentials](ssh-and-credentials.md) for setting up keys, the OS
keychain, and secret files. The full annotated reference is
[`config.yaml.example`](../../config.yaml.example).

## NAS over SSH

This recipe covers a Synology or TrueNAS box or a generic Linux NAS. Adjust
`sftp.host` and `sftp.remote_path` for your server (for example `/volume1/photo`
on Synology, `/mnt/tank/photos` on TrueNAS, or `/srv/photos` on a Linux box).

```yaml
name: "NAS photos"
sftp:
  host: nas.example.com
  port: 22
  user: photos
  key_path: ~/.ssh/id_ed25519
  remote_path: /volume1/photo
local_path: ~/Pictures/nas
sync:
  interval: 5m
  workers: 4
  extensions:
    - .jpg
    - .jpeg
    - .png
    - .heic
    - .heif
    - .tiff
    - .raw
    - .cr2
    - .cr3
    - .arw
    - .nef
    - .dng
    - .mov
    - .mp4
  exclude:
    - "@eaDir/**"
    - "#recycle/**"
    - "**/thumbnails/**"
    - "._*"
    - "**/._*"
    - ".DS_Store"
  folder_structure: year_month
  collision_policy: rename
  verify: size
  group_sidecars: true
  max_attempts: 3
```

Notes:

- Synology stores metadata and thumbnails in `@eaDir`, and deleted items in
  `#recycle`. Excluding those keeps non-photo files out of your library.
- `._*` matches a top-level AppleDouble file relative to `remote_path`;
  `**/._*` matches one at any depth. The same applies to `.DS_Store` if it
  appears in subfolders (`**/.DS_Store`).
- If the NAS uses password authentication instead of a key, replace `key_path`
  with `password_file: ~/.config/sftpsync/nas-password` or
  `password_keychain: sftpsync/nas`. Set only one of `password`,
  `password_file`, and `password_keychain`.

## Raspberry Pi or home server

This recipe pulls photos from a Raspberry Pi or home server running an SFTP
server into a workstation library. If you use a `Host` alias in `~/.ssh/config`,
set `sftp.host` to the alias; keep `sftp.user` set to your SSH user.

```yaml
name: "Raspberry Pi uploads"
sftp:
  host: pi
  port: 22
  user: pi
  key_path: ~/.ssh/id_ed25519
  remote_path: /home/pi/photos/incoming
local_path: ~/Pictures/pi-incoming
sync:
  interval: 60s
  workers: 2
  extensions:
    - .jpg
    - .jpeg
    - .png
    - .heic
    - .mov
    - .mp4
  folder_structure: year_month
  collision_policy: rename
  verify: sha256
  group_sidecars: true
  max_attempts: 3
```

Notes:

- `verify: sha256` hashes each downloaded file and reads the remote file again
  to compare digests, which catches a corrupted transfer on an unreliable
  connection at the cost of a second remote read per verified file. Use
  `verify: size` to avoid that extra read; see
  [Photos and verification](photos-and-verification.md#verification-modes).
- A `Host` alias can supply `HostName`, `Port`, and `IdentityFile` from
  `~/.ssh/config`. See
  [Using ~/.ssh/config](ssh-and-credentials.md#using-sshconfig).

## Phone SFTP app

This recipe pulls a phone camera roll exposed by an SFTP app on iOS or Android.
Set `sftp.host`, `sftp.user`, and `sftp.remote_path` to the values your app
shows. Many apps expose the shared folder as `/` or a path such as
`/DCIM/Camera`; check the app's status screen.

```yaml
name: "Phone camera roll"
sftp:
  host: phone-sftp.example.com
  port: 22
  user: phone
  password_file: ~/.config/sftpsync/phone-password
  remote_path: /DCIM/Camera
local_path: ~/Pictures/phone
sync:
  interval: 5m
  workers: 2
  extensions:
    - .jpg
    - .jpeg
    - .png
    - .heic
    - .heif
    - .mov
    - .mp4
    - .aae
  exclude:
    - "**/.trashed/**"
    - "**/.thumbnails/**"
  folder_structure: year_month
  collision_policy: rename
  verify: size
  group_sidecars: true
  max_attempts: 5
```

Notes:

- Phone SFTP apps usually use a password. Store it in a file with
  `chmod 600` and reference it with `password_file`, or store it in the OS
  keychain and use `password_keychain`. Do not put the password directly in
  YAML.
- The phone must be reachable and the SFTP app running when the job polls.
  Mobile networks, Wi-Fi changes, and background limits can change or stop the
  endpoint; update the config and run `sftpsync reload <id>` after a change.
- Live Photos are usually a `.heic` or `.jpg` paired with a same-stem `.mov`,
  and edited photos may have a same-stem `.aae` sidecar. `group_sidecars: true`
  keeps those files in the same dated folder. See
  [Photos and verification](photos-and-verification.md#sidecar-grouping).

## Initial backfill with date range, filters, bandwidth cap, and quiet hours

Use date bounds and filters for a large first import, and cap bandwidth or
schedule the work for times when the link is quiet.

```yaml
name: "NAS backfill 2024-2025"
sftp:
  host: nas.example.com
  port: 22
  user: photos
  key_path: ~/.ssh/id_ed25519
  remote_path: /volume1/photo
local_path: ~/Pictures/nas-backfill
sync:
  interval: 1h
  workers: 2
  extensions:
    - .jpg
    - .jpeg
    - .png
    - .heic
    - .raw
    - .cr2
    - .cr3
    - .arw
    - .nef
    - .dng
    - .mov
    - .mp4
  include:
    - "2024/**"
    - "2025/**"
  exclude:
    - "@eaDir/**"
    - "#recycle/**"
    - "**/thumbnails/**"
    - "**/._*"
    - "**/*.tmp"
  since: "2024-01-01"
  until: "2025-12-31"
  folder_structure: year_month_day
  collision_policy: rename
  verify: size
  group_sidecars: true
  max_attempts: 3
  max_bytes_per_sec: 1048576
  quiet_hours:
    start: "22:00"
    end: "07:00"
    timezone: "Europe/London"
```

### Date range: `since` and `until`

- Both bounds are inclusive and filter on the remote file's modification time
  (`mtime`), before download. The daemon does not download out-of-range files
  to read their EXIF data.
- A date-only value uses UTC: `since: "2024-01-01"` means the start of that day
  in UTC, and `until: "2025-12-31"` includes the whole day through its final
  instant.
- An RFC3339 timestamp sets an exact inclusive instant, for example
  `"2024-06-01T00:00:00+01:00"`.
- `since` must not be after `until`, and a malformed bound fails validation.

After the backfill finishes, remove or adjust `since` and `until`, validate,
and reload:

```bash
sftpsync validate ~/.config/sftpsync/jobs/backfill.yaml
sftpsync reload <id>
```

### Include and exclude globs

Patterns match slash-separated remote paths relative to `sftp.remote_path`.
Precedence is exact:

1. **Exclude wins.** If `exclude` is non-empty and any pattern matches, the
   file is skipped.
2. **Include restricts.** If `include` is non-empty and no pattern matches, the
   file is skipped.
3. **Extensions filter.** If `extensions` is non-empty, the file extension must
   match one of the entries, case-insensitively.
4. Otherwise the file is eligible.

Empty lists impose no restriction. Pattern syntax:

| Pattern | Matches |
| --- | --- |
| `*` | Any characters except `/`, within one path segment. |
| `**` | Zero or more path segments. |
| `?` | One character except `/`. |
| `[...]` | A character class, for example `IMG_[0-9].jpg`. |

A leading `/` or `./` is normalized away. An invalid pattern (for example an
unclosed `[`) fails config validation. Pattern matching is case-sensitive; match
the remote path casing.

### Bandwidth cap: `max_bytes_per_sec`

- Value is bytes per second for the whole job, shared across all download
  workers. Omitted or `0` means unlimited; negative values are rejected.
- `1048576` is 1 MiB/s. Combine it with a lower `workers` value when a link is
  narrow.

### Quiet hours

- `start` and `end` are 24-hour `HH:MM` in the IANA `timezone` (default `UTC`).
  They must differ. A window whose `start` is later than its `end` wraps past
  midnight.
- During quiet hours no new scan cycle starts, including a manual
  `sftpsync sync <id>` or Web UI **Sync Now**; those requests wait for the
  window to end. A batch that was already running finishes. The Web UI shows a
  **Paused by schedule** badge, and the API reports `paused_by_schedule: true`.
  Manual pause is independent; see
  [Troubleshooting](troubleshooting.md#paused_by_schedule-vs-manual-pause).
- Changing quiet hours requires editing the config and reloading the job.

## Name, validate, test, and reload

### Human-readable `name`

`name` is an optional top-level field:

```yaml
name: "Sony A7IV"
```

The CLI `NAME` column and `sftpsync status` show it; the Web UI and tray apps
use it too. When `name` is empty, clients fall back to the config filename stem
and then the job ID. Changing `name` takes effect after `sftpsync reload <id>`
or saving in the Web UI.

### Offline validation and dry-run test

```bash
sftpsync validate config.yaml
sftpsync validate --json config.yaml

sftpsync test config.yaml
sftpsync test --json config.yaml
```

- `validate` loads and validates the config without contacting the daemon or
  the SFTP server. It checks required fields, defaults, secret-source conflicts,
  date bounds, quiet hours, and globs. It also warns about a plaintext password
  and about a config file readable by group or others. It exits `0` when the
  config is valid (even with warnings) and `1` when invalid.
- `test` validates the config, connects to the SFTP server, walks
  `sftp.remote_path`, and applies extensions, include/exclude globs, and date
  bounds. It reports remote file count, eligible and excluded counts, eligible
  bytes, up to ten sample paths, destination writability, and free space. It
  does not download files, read EXIF metadata, or write to the destination. A
  partial walk reports a warning. It exits `0` when the dry run succeeds and
  `1` when it fails.
- Both accept `--json`. The Web UI wizard's **Run test** uses the same dry-run
  logic.

See [Troubleshooting](troubleshooting.md#validation-and-dry-runs) for what to do
when either command fails.

### Reload a job in place

```bash
sftpsync reload <id>
```

`reload` loads the job's config again and swaps in a fresh syncer while keeping
the job ID, the per-job manifest path, the added timestamp, the transfer
history, and the paused state. A config error leaves the running job untouched
and returns an error. In the Web UI, editing a job and choosing **Save changes**
validates the new YAML, replaces the config atomically, and reloads in place;
if validation or reload fails, the original config and running job remain.

## Configuration reference

| Key | Default | Values / notes |
| --- | --- | --- |
| `name` | empty | Optional label for CLI, Web UI, and tray. |
| `sftp.host` | required | Hostname or `~/.ssh/config` alias. |
| `sftp.port` | `22` | 1–65535. A non-22 value here overrides a `Port` in `~/.ssh/config`. |
| `sftp.user` | required | SSH user. |
| `sftp.password` | empty | Plaintext; discouraged. Triggers a warning unless it uses `${ENV_VAR}`. |
| `sftp.password_file` | empty | Path to a file containing the password. Set only one of `password`, `password_file`, `password_keychain`. |
| `sftp.password_keychain` | empty | Keychain or Secret Service reference `service/account`. |
| `sftp.key_path` | empty | Private key path; `~` is expanded. |
| `sftp.passphrase_file` | empty | Path to a file containing the key passphrase. |
| `sftp.passphrase_keychain` | empty | Keychain reference for the key passphrase. Set at most one of `passphrase_file` and `passphrase_keychain`. |
| `sftp.remote_path` | required | Remote directory to scan. |
| `sftp.insecure_ignore_host_key` | `false` | Setting `true` disables host-key verification and prints a warning. Not recommended. |
| `local_path` | required | Local destination directory; `~` is expanded. |
| `sync.interval` | `60s` | Poll interval; must be greater than zero. |
| `sync.workers` | `4` | Concurrent download workers per job. |
| `sync.extensions` | empty (all files) | Extension allowlist; matching is case-insensitive. |
| `sync.include` | empty | Remote-relative glob allowlist. |
| `sync.exclude` | empty | Remote-relative glob denylist; wins over include. |
| `sync.since` | empty | Inclusive lower `mtime` bound, `YYYY-MM-DD` (UTC start of day) or RFC3339. |
| `sync.until` | empty | Inclusive upper `mtime` bound, `YYYY-MM-DD` (UTC end of day) or RFC3339. |
| `sync.folder_structure` | `none` | `none`, `year`, `year_month`, or `year_month_day`. |
| `sync.collision_policy` | `rename` | `rename`, `skip`, or `error`. |
| `sync.max_attempts` | `3` | Per-file attempts including the first; 1–10. |
| `sync.verify` | `size` | `size` or `sha256`. |
| `sync.group_sidecars` | `true` | Keep RAW+JPEG, Live Photo, and sidecar stems together. |
| `sync.max_bytes_per_sec` | `0` (unlimited) | Job-wide bytes per second; negative values are rejected. |
| `sync.quiet_hours.start` | — | `HH:MM`, 24-hour. Must differ from `end`. |
| `sync.quiet_hours.end` | — | `HH:MM`, 24-hour. |
| `sync.quiet_hours.timezone` | `UTC` | IANA timezone name such as `Europe/London`. |
| `state_path` | — | Accepted by the config loader, but the daemon overrides it with `~/.local/share/sftpsync/jobs/<id>.json`; do not rely on it under the daemon. |

See [Photos and verification](photos-and-verification.md) for how
`folder_structure`, `group_sidecars`, `collision_policy`, and `verify` behave,
and [SSH and credentials](ssh-and-credentials.md) for every credential option.

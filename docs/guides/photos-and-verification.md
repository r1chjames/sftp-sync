# Photos and verification

sftpsync can sort synced photos into folders by capture date, keep RAW+JPEG and
Live Photo files together, resolve filename collisions without overwriting an
unrelated file, and verify transfers by metadata or SHA-256.

## EXIF folder structures

Set `sync.folder_structure` in the job config:

| Value | Destination example for `IMG_1234.CR3` | Behaviour |
| --- | --- | --- |
| `none` (default) | `~/Pictures/sftp-sync/2024/06/IMG_1234.CR3` | Preserve the remote directory structure under `local_path`. |
| `year` | `~/Pictures/sftp-sync/2024/IMG_1234.CR3` | Group by capture year. |
| `year_month` | `~/Pictures/sftp-sync/2024/06/IMG_1234.CR3` | Group by capture year and month. |
| `year_month_day` | `~/Pictures/sftp-sync/2024/06/15/IMG_1234.CR3` | Group by capture year, month, and day. |

When EXIF folder organisation is enabled, the folder path comes from the file's
capture date, while the filename stays the same as the remote filename. A file
whose capture date cannot be read falls back to the remote directory structure
under `local_path` (the same destination as `none`). The daemon sets the local
file's modification time to the capture date when one is available; otherwise
it keeps the remote file's modification time.

The date used is the file's EXIF `DateTimeOriginal`, falling back to the
general EXIF `DateTime` tag. For sidecar groups, the first readable capture
date in the group is used for every member.

## Supported metadata formats

Capture dates are read from the downloaded staging file before it is moved into
its destination:

| Format | How the capture date is read |
| --- | --- |
| JPEG | EXIF `DateTimeOriginal` via `goexif` (or EXIF `DateTime` fallback). |
| TIFF and TIFF-based raw files such as DNG, ARW, and NEF | TIFF EXIF via `goexif`. |
| HEIC / HEIF | EXIF item inside the ISO BMFF container. |
| Canon CR3 | Canon CMT metadata boxes, with the `mvhd` creation time as fallback. |
| MOV / MP4 / M4V | `mvhd` container creation time. |

Other files, files with corrupt or missing metadata, and files without a
capture date are still downloaded. They keep the remote directory structure as
described above. A corrupt or unreadable metadata box does not fail the
transfer.

## Sidecar grouping

`sync.group_sidecars` defaults to `true`. Files in the same remote directory
that share a filename stem (case-insensitive) are downloaded together by one
worker and placed in the same destination folder:

- RAW+JPEG pairs such as `IMG_1234.CR3` and `IMG_1234.JPG`.
- Live Photos such as `IMG_1234.HEIC` and `IMG_1234.MOV`.
- Sidecars such as `IMG_1234.XMP`, `IMG_1234.AAE`, or other same-stem
  extensions that are eligible under your filters.

The first readable capture date in the group wins the shared folder, so a
sidecar without EXIF data follows its photo. A destination already recorded in
the manifest for a file always wins, so pairs that were split by an earlier sync
are updated in place rather than moved into the same folder.

Set `group_sidecars: false` to place every file independently using its own
date or the remote layout. The flag has no extra effect with
`folder_structure: none`, where every file keeps the remote directory layout.

## Collision policies

A collision happens when the destination path is already occupied, for example
two remote files share a basename and capture date, or a local file already
exists at the destination. `sync.collision_policy` decides what happens:

| Policy | Behaviour |
| --- | --- |
| `rename` (default) | Writes `IMG_0001-2.JPG` beside an existing `IMG_0001.JPG`, then tries `-3`, `-4`, and so on up to 1000 attempts before failing. |
| `skip` | Leaves the existing file alone and records the file as skipped in status and history. |
| `error` | Fails the file with the reason. |

No policy overwrites an unrelated local file. The destination chosen for each
file is recorded in the manifest, so a later change to that remote file updates
the same local file (even a renamed one) instead of renaming it again.

With `collision_policy: skip` and `folder_structure: none`, the destination is
known before downloading, so a skipped file is not transferred again on every
poll. With EXIF folder organisation, the destination is only known after the
staging file's metadata is read, so a skipped file is staged and discarded each
poll until the conflict is resolved.

## Verification modes

`sync.verify` chooses how far the daemon goes to confirm a local file matches
the remote file.

| Mode | Behaviour |
| --- | --- |
| `size` (default) | Trust the manifest's modification time and size. A file is downloaded when it is new, its remote size or modification time changed, or its manifest entry is missing. A local file at the expected path that is not in the manifest is adopted only when its size matches the remote file, so an empty or truncated file is downloaded instead of being recorded as synced. No SHA-256 is stored and no extra remote read is made. |
| `sha256` | Compare content hashes in addition to the size check. A local file without a manifest entry is adopted only when the local and remote SHA-256 digests match. A downloaded file is hashed while staged and the remote file is read again to hash it; a mismatch is treated as a retryable transfer failure and the staged file is removed before it can reach the destination. The verified digest is stored in the manifest. |

In `sha256` mode, hashing streams the file and stops on shutdown or job stop. If
the server refuses the second read needed to hash the remote file during
verification, the daemon logs a warning and keeps the successfully transferred
file without a digest rather than discarding it.

Regardless of verification mode:

- Every download writes a temporary `.sftpsync-*` staging file and commits it
  with an atomic rename.
- Transient transfer failures (dropped connection, timeout, truncated transfer)
  retry up to `sync.max_attempts` with exponential backoff and jitter. A file
  that still fails is left out of the manifest and retried on the next poll.
- Before a batch starts, the daemon checks that the destination filesystem can
  hold the batch plus 64 MiB. If it cannot, the cycle fails before downloading
  instead of filling the disk.
- Staging files left in the destination by an interrupted run are removed when
  a job starts, but only those older than 24 hours. Ordinary files are never
  removed.

## Manifest, history, and backups

The daemon stores runtime state under `~/.local/share/sftpsync/`:

| Path | Contents |
| --- | --- |
| `registry.json` | Registered jobs, their config paths, added times, and durable paused state. |
| `jobs/<id>.json` | Per-job sync manifest: remote path to modification time, size, chosen local destination (`local_path`), and an optional `sha256` digest in `sha256` mode. |
| `jobs/<id>.history.jsonl` | Per-job transfer outcomes (`imported`, `renamed`, `skipped`, `failed`). Bounded to 1000 entries and 2 MiB, compacted as it grows. |
| `daemon.sock` | Unix socket while the daemon is running (mode `0600`). |
| `sftpsyncd.log` | Unified daemon log path; `.1` is a rotated backup. |

Job configs created by `sftpsync init` and the Web UI live in
`~/.config/sftpsync/jobs/`. A config added with `sftpsync add` can live
anywhere; the Web UI creates and adds new configs only inside
`~/.config/sftpsync/jobs/`, while saving an edit writes back to that job's
existing config path. The daemon ignores `state_path` in a job config and
assigns each job its manifest path from the job ID.

### Back up the state

Stop the daemon for a consistent snapshot, then copy both the data and config
directories:

```bash
# macOS LaunchAgent: unload the daemon
launchctl bootout gui/$(id -u) ~/Library/LaunchAgents/com.r1chjames.sftpsyncd.plist

# Linux systemd user unit: stop the daemon
systemctl --user stop sftpsyncd

# If you run sftpsyncd manually instead, stop it with:
# sftpsync stop

mkdir -p ~/Backups/sftpsync-state/data ~/Backups/sftpsync-state/config
cp -Rp ~/.local/share/sftpsync/. ~/Backups/sftpsync-state/data/
cp -Rp ~/.config/sftpsync/. ~/Backups/sftpsync-state/config/
chmod -R go-rwx ~/Backups/sftpsync-state
```

The config directory may contain plaintext legacy passwords or paths to secret
files, so keep the backup private. Secret files and private keys stored outside
`~/.config/sftpsync` are not included; back them up separately if needed.
Keychain entries stay on the machine where they were created.

Start the daemon again after the copy:

```bash
# macOS LaunchAgent
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.r1chjames.sftpsyncd.plist

# Linux systemd user unit
systemctl --user start sftpsyncd
```

If you run `sftpsyncd` manually, start it directly. Note that `sftpsync stop`
requests a graceful shutdown but the macOS LaunchAgent's `KeepAlive` restarts
the daemon, so unload the LaunchAgent to keep it stopped for the copy.

### Restore or migrate to another machine

With the daemon stopped on the destination machine, restore both directories
before starting it:

```bash
mkdir -p ~/.local/share/sftpsync ~/.config/sftpsync
cp -Rp ~/Backups/sftpsync-state/data/. ~/.local/share/sftpsync/
cp -Rp ~/Backups/sftpsync-state/config/. ~/.config/sftpsync/
chmod 600 ~/.config/sftpsync/jobs/*.yaml
```

Keep these points in mind:

- **Job IDs and manifests are paired by filename.** `jobs/<id>.json` and
  `jobs/<id>.history.jsonl` belong to the job ID in `registry.json`. Do not
  rename job files independently. Re-adding a config creates a new job ID and a
  fresh manifest, so the job no longer sees its old manifest history.
- **Config paths in the registry must exist.** The daemon restores each job by
  loading the `config_path` recorded in `registry.json`. If you move config
  files to a different absolute path, the daemon logs
  `skipping job: config load failed` and skips that job until the path is
  fixed. Restore configs at the same paths, or update the `config_path` values
  in `registry.json` while the daemon is stopped. Keep each `id` matched to its
  manifest file.
- **Manifest entries record destination paths.** Each file entry stores the
  local destination chosen for it. If you change `local_path` or restore on a
  machine with a different home directory, recorded destinations can still
  point at the old location. The simplest migration is to keep the same
  absolute paths; otherwise start with a fresh job/manifest for the new
  destination and let the daemon adopt or download files there.
- **A lost manifest causes re-downloads.** The manifest is what suppresses
  re-downloading files that are already present. After losing a manifest, a
  local file can be adopted only when it is found at the remote-relative path
  with a matching size (and matching SHA-256 in `sha256` mode). With EXIF date
  folders, files already moved into date directories may not match the expected
  remote-relative path, so they can be downloaded again and named according to
  `collision_policy` (`rename` by default).
- **Recreate credentials locally.** Private keys, secret files, environment
  variables, and OS keychain entries are not in the data directory. Install or
  recreate them on the new machine, and make sure file ownership and `0600`
  permissions are correct for the daemon user.

### Reset a job's sync state

To make a job treat every remote file as new without losing its ID, stop the
daemon, remove or move `~/.local/share/sftpsync/jobs/<id>.json`, and start the
daemon again. Existing local files are adopted or downloaded as described
above, and `collision_policy` applies to any destination already occupied. The
history file is separate; delete `jobs/<id>.history.jsonl` only if you want to
clear recorded outcomes. See also
[Troubleshooting](troubleshooting.md) and
[Job recipes](recipes.md#initial-backfill-with-date-range-filters-bandwidth-cap-and-quiet-hours).

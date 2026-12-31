# Troubleshooting

Start with the read-only diagnostics, then use the symptom table to find the
right section.

```bash
sftpsync version
sftpsync doctor
sftpsync doctor --json
sftpsync list
sftpsync status
sftpsync status <id>
sftpsync logs --lines 200
```

`sftpsync` exits `0` on success, `1` when a request or check fails, and `2` for
an invalid command line. `doctor` exits `1` when any check has status `fail`;
warnings (`warn`) do not make the command fail.

## Symptom to fix

| Symptom | Likely cause | What to do |
| --- | --- | --- |
| `cannot reach daemon (is it running?)` or Web UI shows `sftpsyncd is not reachable` | Daemon stopped, failed to start, or socket missing/unusable | Start or check the service; run `sftpsync doctor`. See [Daemon not running or stale socket](#daemon-not-running-or-stale-socket). |
| `socket not found`, `is not a Unix socket`, or wrong socket permissions in `doctor` | Daemon not running, stale `daemon.sock`, or mode changed | Start `sftpsyncd`; it recreates the socket with mode `0600`. Remove a stale socket only while the daemon is stopped. See [Daemon not running or stale socket](#daemon-not-running-or-stale-socket). |
| `unknown host key for ...` | Host is not in `~/.ssh/known_hosts` | Verify the fingerprint out of band, then add the host with `ssh-keyscan -H`. See [Host key errors](#host-key-errors). |
| `host key MISMATCH ... possible MITM attack` | Server key changed, or an unexpected key is presented | Verify the change out of band; if legitimate, remove the old entry with `ssh-keygen -R` and re-add. Do not disable verification. See [Host key errors](#host-key-errors). |
| `encrypted private key ... requires a passphrase` | Encrypted key referenced by `key_path` without a passphrase source | Set `passphrase_file` or `passphrase_keychain`, or load the key in `ssh-agent` and omit `key_path`. See [Key passphrases and ssh-agent](#key-passphrases-and-ssh-agent). |
| `no auth method available` | No password source, key, or reachable agent | Configure one authentication method; check `SSH_AUTH_SOCK` with `sftpsync doctor`. See [Key passphrases and ssh-agent](#key-passphrases-and-ssh-agent). |
| `remote scan incomplete ...` or `permission denied` | SFTP user cannot read a remote directory or file | Fix remote permissions or exclude unreadable subtrees; use `sftpsync test` to dry-run. See [Permissions, destination, and disk space](#permissions-destination-and-disk-space). |
| `local destination ... is not writable` / `not a directory` | Local path, parent directory, or mount is not writable by the daemon user | Fix ownership/mode or choose a writable path; check with `sftpsync test`. See [Permissions, destination, and disk space](#permissions-destination-and-disk-space). |
| `not enough free space ...` or `disk_space` warning | Destination filesystem lacks space for the batch plus margin, or has under 1 GiB free | Free space or move the destination; see the manifest note before changing `local_path`. See [Permissions, destination, and disk space](#permissions-destination-and-disk-space). |
| Job shows paused with `paused` false, or Web UI shows **Paused by schedule** | `sync.quiet_hours` window is active | Wait for the window to end, or adjust `sync.quiet_hours` and reload. See [`paused_by_schedule` vs manual pause](#paused_by_schedule-vs-manual-pause). |
| `validate` or `test` fails, or a dry run reports warnings | Invalid config, connection/auth/host-key error, unwritable destination, low space, or partial remote walk | Run the command and read the error/warning. See [Validation and dry runs](#validation-and-dry-runs). |
| Web UI shows **Session expired** or `invalid Host header` / `invalid origin` | Single-use token already consumed, server restarted, wrong hostname, or stale session | Reopen the exact `127.0.0.1` URL printed by `sftpsync ui`; restart `sftpsync ui` if needed. See [Web UI session and token problems](#web-ui-session-and-token-problems). |
| Tray **Copy Error** fails with `copy error failed: no clipboard tool found` | Linux has no `wl-copy`, `xclip`, or `xsel` installed | Install `wl-clipboard`, `xclip`, or `xsel`. See [Missing Linux clipboard tools](#missing-linux-clipboard-tools). |
| No desktop notifications | Tray app not running, Notifications unchecked, or `notify-send` missing on Linux | Run the tray app; check its Notifications checkbox and Linux notification daemon. See [Desktop notifications not appearing](#desktop-notifications-not-appearing). |
| `sftpsync logs` says `log file not found` | No file at the unified log path yet, or the daemon logs to journald on Linux | Start the daemon through the service/app that writes the file, or use `journalctl --user -u sftpsyncd`. See [Daemon log file and rotation](services-and-logging.md#daemon-log-file-and-rotation). |
| macOS blocks `sftpsyncbar.app` as unsigned | Code signing/notarization deferred in issue #36 | Right-click Open or clear `com.apple.quarantine`. See [Quick start](quickstart.md#macos-gatekeeper-and-unsigned-builds). |
| Homebrew install does not exist | Tap repository not created yet (issue #35) | Use `install.sh` or build from source. See [Quick start](quickstart.md#install-with-installsh). |

## Daemon not running or stale socket

The daemon listens only on the Unix socket
`~/.local/share/sftpsync/daemon.sock` (mode `0600`). The CLI reports:

```text
cannot reach daemon (is it running?): ...
```

Check the service and socket:

```bash
sftpsync doctor
ls -la ~/.local/share/sftpsync/daemon.sock
```

Start or restart the daemon:

- macOS LaunchAgent:

  ```bash
  launchctl print gui/$(id -u)/com.r1chjames.sftpsyncd
  launchctl kickstart -k gui/$(id -u)/com.r1chjames.sftpsyncd
  ```

- Linux systemd user unit:

  ```bash
  systemctl --user status sftpsyncd
  systemctl --user restart sftpsyncd
  journalctl --user -u sftpsyncd -n 100 --no-pager
  ```

- Manual start (for example when installed with `--no-service`):

  ```bash
  sftpsyncd
  ```

`sftpsyncd` removes any stale socket path before listening, so a leftover
`daemon.sock` from a crashed process does not block a new start. If a file is in
the way that the daemon cannot remove, or the socket has wrong permissions,
stop every daemon and handle it manually:

```bash
# Only while no daemon is running
rm -f ~/.local/share/sftpsync/daemon.sock

# Or fix permissions if a running daemon's socket is too open
chmod 600 ~/.local/share/sftpsync/daemon.sock
```

`doctor` reports:

- `socket`: `socket not found` if the daemon is not running; fix: start
  `sftpsyncd`.
- `socket`: `is not a Unix socket`; fix: remove stale `daemon.sock` and restart.
- `socket`: `permissions 0644 ...`; fix: `chmod 600` or restart the daemon.

If `sftpsyncd` fails to start, its error goes to the service log:
`~/.local/share/sftpsync/sftpsyncd.log` on macOS, or the systemd journal on
Linux by default. `address already in use` for the socket usually means another
daemon is already running or a stale socket exists. The API uses the daemon
context; `sftpsync stop` requests a graceful shutdown.

On macOS the daemon LaunchAgent has `KeepAlive` set, so `sftpsync stop` or any
exit causes launchd to restart it. Use `launchctl bootout` to keep it stopped.
On Linux the unit uses `Restart=on-failure`, so a clean stop stays stopped. See
[Services and logging](services-and-logging.md) for service commands.

## Host key errors

sftpsync verifies the SSH server host key against `~/.ssh/known_hosts` on every
connection. That file must exist. `insecure_ignore_host_key: true` disables the
check and prints `WARNING: host key verification is disabled` to stderr; do not
use it to get past a mismatch. See
[Host-key verification and known_hosts](ssh-and-credentials.md#host-key-verification-and-known_hosts).

### Unknown host key

```text
host key: unknown host key for photos.example.com (ssh-ed25519, SHA256:...); verify this fingerprint out-of-band, then trust it with: ssh-keyscan photos.example.com >> ~/.ssh/known_hosts
```

The message includes the presented fingerprint and a `ssh-keyscan` command; for
a non-default port the command includes `-p <port>`.

1. Verify the fingerprint out of band against the server or hosting console.
2. Add the host key:

   ```bash
   ssh-keyscan -H photos.example.com >> ~/.ssh/known_hosts
   # Non-default port:
   ssh-keyscan -H -p 2222 nas.example.com >> ~/.ssh/known_hosts
   ```

3. Retry with `sftpsync test <config-file>` or `sftpsync sync <id>`.

If `~/.ssh/known_hosts` does not exist, the error says
`host key: loading known_hosts (...): ... — add the host first with ssh-keyscan`.
Create `~/.ssh` if needed (`chmod 700 ~/.ssh`) and add the host as above.

Host-key verification uses the resolved `HostName` from `~/.ssh/config` and the
resolved port. If `sftp.host` is an alias, add the resolved host (and port) to
`known_hosts`.

### Changed host key

```text
host key: host key MISMATCH for photos.example.com (ssh-ed25519, presented SHA256:...); expected /home/me/.ssh/known_hosts:12 (ssh-ed25519 SHA256:...); warning: possible MITM attack
```

This is a security warning, not a stale-file annoyance.

1. Find out whether the server was legitimately reinstalled, rekeyed, or
   replaced, and confirm the new fingerprint out of band.
2. If the change is legitimate, remove the old entry and add the new one:

   ```bash
   ssh-keygen -R photos.example.com
   ssh-keygen -R '[nas.example.com]:2222'   # if the host uses a non-default port
   ssh-keyscan -H photos.example.com >> ~/.ssh/known_hosts
   ```

   Note that `ssh-keyscan` adds a new entry; removing the old one first prevents
   a mismatch from the stale line.
3. If the change is unexpected, stop and investigate the network, DNS, and
   server. Do not set `insecure_ignore_host_key` to continue.

To inspect entries and fingerprints:

```bash
ssh-keygen -F photos.example.com -l
ssh-keygen -F '[nas.example.com]:2222' -l
ssh-keygen -lf ~/.ssh/known_hosts
```

## Key passphrases and ssh-agent

### Encrypted private key

```text
auth: encrypted private key /home/me/.ssh/id_ed25519 requires a passphrase; set sftp.passphrase_file or sftp.passphrase_keychain, or add the key to ssh-agent
```

The daemon found the key at `sftp.key_path` but needs its passphrase. Choose one:

- Set `sftp.passphrase_file: ~/.config/sftpsync/id_ed25519-passphrase` and make
  the file mode `0600`.
- Set `sftp.passphrase_keychain: sftpsync/work-key` and store the passphrase in
  the OS keychain or Secret Service.
- Add the key to `ssh-agent` (`eval "$(ssh-agent -s)"`, `ssh-add
  ~/.ssh/id_ed25519`) and remove `key_path` so the agent supplies it.

If `key_path` points at an encrypted key and no passphrase reference is set,
the daemon fails at the passphrase error before it tries the agent. See
[SSH and credentials](ssh-and-credentials.md#passphrase-protected-keys).

### No auth method available

```text
auth: no auth method available: set sftp.password, sftp.key_path, or ensure ssh-agent is running (SSH_AUTH_SOCK)
```

None of the configured methods produced a credential:

- If using the agent, check that the daemon's environment has `SSH_AUTH_SOCK`
  and that `ssh-add -l` lists a key. `sftpsync doctor` reports the `ssh_agent`
  check as `WARN` if `SSH_AUTH_SOCK` is unset, stale, or not a socket.
- A LaunchAgent or systemd user unit does not automatically inherit an agent
  socket from your interactive shell. Start the service with the right
  environment, or use `key_path`, `password_file`, or `password_keychain`.
- Check for conflicting config: set only one of `password`, `password_file`,
  and `password_keychain`, and at most one of `passphrase_file` and
  `passphrase_keychain`. Validation reports conflicts.

### Keychain lookup fails on Linux

`password_keychain` and `passphrase_keychain` on Linux call `secret-tool
lookup service <service> account <account>`. A failure usually means
`secret-tool` is not installed, no Secret Service provider is running in the
desktop session, or the entry has a different service/account pair. See
[OS keychain and Secret Service](ssh-and-credentials.md#os-keychain-and-secret-service).

### Service environment for `${ENV_VAR}`

If a config uses `${SFTP_PASSWORD}`, the variable must be set in the daemon
service's environment, not only your terminal. Check by running `sftpsync
validate <config>` in the same environment and by adding the variable to the
LaunchAgent `EnvironmentVariables` or systemd `Environment=`/`EnvironmentFile=`
and restarting the service.

## Permissions, destination, and disk space

### Remote permission denied or partial scan

A directory the SFTP user cannot read does not stop the whole walk, but it
makes the scan incomplete. The file count is partial, the cycle is marked
failed, and the status shows a bounded summary:

```text
error: remote scan incomplete: 3 path(s) could not be read; first /photos/private: permission denied (2 more in the daemon log)
```

Every unreadable path is logged in the daemon log. If the root
`sftp.remote_path` itself cannot be read, the cycle fails with `walk
<remote_path>: unreadable: ...` instead.

Fixes:

- Make sure the SSH/SFTP user has read and directory-traverse permission on the
  remote path and its subdirectories.
- Or exclude unreadable trees with `sync.exclude` and `sftpsync reload <id>`.
- Run `sftpsync test <config>` to see remote counts and `remote scan incomplete`
  as a warning without downloading anything.

A partial scan is not treated as an inventory of the server. Nothing, including
any future deletion feature, may act on a partial scan.

### Local destination not writable

`sftpsync test` checks the destination without creating anything and reports:

```text
local destination /path/to/dest is not writable
```

or

```text
local destination /path/to/dest is not a directory
```

or

```text
check local destination /path/to/dest: ...
```

When the daemon downloads, directory creation and atomic renames can also fail
with `mkdir: permission denied` or `rename: ...`.

Fixes:

- Make sure `local_path` is a directory (or its nearest existing parent is
  writable) for the user running `sftpsyncd`. For a LaunchAgent or systemd user
  service, that is your user.
- Check ownership and permissions on the destination and its parents.
- Check that the destination volume is mounted and writable.
- After changing `local_path`, read the manifest destination note in
  [Photos and verification](photos-and-verification.md#restore-or-migrate-to-another-machine)
  before reloading an existing job.

Validation and `doctor` also warn when a config file is readable by group or
other users:

```text
/home/me/.config/sftpsync/jobs/my-job.yaml has permissions 0644; run chmod 600 /home/me/.config/sftpsync/jobs/my-job.yaml to restrict access
```

Run the suggested `chmod 600`.

### Low disk space

Before a batch downloads, the daemon compares the batch size plus a 64 MiB
margin with free space on the destination filesystem. If it will not fit, the
cycle fails before downloading:

```text
not enough free space in /path/to/dest: ... free, batch needs ... plus 64.0 MB of margin
```

`doctor`'s `disk_space` check warns when a job destination has less than 1 GiB
free, or when free space cannot be determined (for example, the path does not
exist yet). Free space or move the destination to a volume with room. If the
free-space query is unsupported on the platform, the pre-batch check is skipped
and a transfer that runs out of space fails normally.

### Failed transfers and retries

A transient failure (dropped connection, timeout, truncated transfer) is retried
up to `sync.max_attempts` with exponential backoff and jitter. A persistent
failure is reported immediately. Failed files are left out of the manifest, so
the next poll tries them again. A batch with failures reports a bounded summary
such as:

```text
error: 3 of 120 file(s) failed (2 more in the daemon log); first /photos/IMG_0042.JPG: open remote: connection lost
```

The full error for every file is in the daemon log. Use `sftpsync logs` and
`sftpsync history --outcome failed` to inspect failures. Staging files left by
an interrupted run are removed at job start only if they are older than 24
hours; ordinary files are never removed.

## paused_by_schedule vs manual pause

There are two independent reasons a job can be paused:

- **Manual pause** (`sftpsync pause <id>` or **Pause** in the Web UI/tray):
  sets the durable `paused` state in `registry.json`, survives daemon
  restarts, and requires `sftpsync resume <id>` (or **Resume**) to clear. Resume
  also triggers an immediate scan, subject to quiet hours. `sftpsync status`
  shows `paused: yes` and phase `paused`; the Web UI shows the paused badge.
  Pausing lets files already copying finish and commit atomically; it stops
  starting new scans or downloads.
- **Quiet hours** (`sync.quiet_hours`): computed from the current time and the
  configured window/timezone. During the window the job reports phase `paused`
  and the API includes `paused_by_schedule: true` (the Web UI shows **Paused by
  schedule**), while `paused` remains `false`. No new scan cycle starts,
  including a manual `Sync Now`; that request waits for the window to end. A
  batch already running finishes. The state clears automatically when the
  window ends.

If a job looks paused during quiet hours, wait for the window to end. Check the
config and reload after changing `quiet_hours`:

```bash
sftpsync validate ~/.config/sftpsync/jobs/my-job.yaml
sftpsync reload <id>
```

`sftpsync resume <id>` clears a manual pause but does not override quiet hours.
If a job is manually paused, `resume` it explicitly even if the quiet window has
ended.

## Validation and dry runs

| Command | Contacts daemon | Contacts SFTP | What it checks |
| --- | --- | --- | --- |
| `sftpsync validate [--json] <config-file>` | No | No | Loads the config, validates required fields, defaults, secret-source conflicts, globs, date bounds, and quiet hours. Emits warnings for a plaintext password and for config file permissions. |
| `sftpsync test [--json] <config-file>` | No | Yes | Runs validation, connects (including auth and host-key verification), walks `sftp.remote_path`, applies extensions/include/exclude/date bounds, reports remote and eligible counts, bytes, up to ten sample paths, destination writability, and free space. Does not write to the destination or read EXIF metadata. |

`sftpsync validate` prints `config valid: <path>` and warnings; invalid configs
print `invalid config: ...` and exit `1`. `--json` returns fields including
`valid`, `config_path`, `name`, `warnings`, and `error`.

`sftpsync test` prints counts, destination status, free space, sample paths,
and warnings. A partial remote walk is returned as a warning (the command still
succeeds); an unreachable server, auth or host-key failure, invalid config, or
unwritable destination fails with exit `1`. With `--json`, the output includes
`ok`, `valid`, `config_path`, `name`, `connected`, `remote_files`,
`eligible_files`, `eligible_bytes`, `sample`, `destination_path`,
`destination_writable`, `free_bytes`, `free_space_known`,
`free_space_sufficient`, `warnings`, and `error`. The Web UI wizard's **Run
test** uses the same dry-run logic and reports the same fields (plus
`excluded_files`).

Use `test` before adding a job or after changing credentials, filters, or the
remote path. If `test` succeeds but a real sync fails, inspect the daemon log
for transfer-time errors such as disk space, file permissions, or server
disconnects.

## Doctor and Web UI diagnostics

`sftpsync doctor` runs nine read-only checks in a fixed order. `sftpsync doctor
--json` emits `{"ok": bool, "version": "...", "checks": [{"name", "status",
"detail", "fix"}]}`. Status values are `ok`, `warn`, and `fail`; `fix` is present
when a next command is known. The command exits `0` when there are no `fail`
checks (warnings are allowed) and `1` otherwise.

| Check | What it looks at | Common fix |
| --- | --- | --- |
| `version` | Client version; `dev` builds warn | Install a released version with `sftpsync upgrade`. |
| `daemon` | Whether the daemon API responds through the socket | Start `sftpsyncd`; see [Daemon not running or stale socket](#daemon-not-running-or-stale-socket). |
| `socket` | `~/.local/share/sftpsync/daemon.sock` exists, is a Unix socket, and has mode `0600` | Start the daemon, remove a stale socket while stopped, or `chmod 600`. |
| `registry` | `~/.local/share/sftpsync/registry.json` is readable and parses | Back up and remove a corrupt registry, then re-add jobs; see the note below. |
| `job_configs` | Each registered job's config loads and validates; includes config warnings | Fix the listed config, `chmod 600`, migrate plaintext passwords to secret references, or remove a broken job. |
| `ssh_agent` | `SSH_AUTH_SOCK` is set, exists, and is a socket | Start `ssh-agent` and `ssh-add`, or unset a stale `SSH_AUTH_SOCK`; key/password auth still works. |
| `known_hosts` | `~/.ssh/known_hosts` exists and is readable | Add host keys with `ssh-keyscan -H <host> >> ~/.ssh/known_hosts`; fix permissions. |
| `log_file` | `~/.local/share/sftpsync/sftpsyncd.log` exists and is within the 10 MiB limit | Rotate or remove an oversized log; start the daemon to create it. |
| `disk_space` | Free space for each loaded job destination; warns below 1 GiB or when unknown | Ensure each `local_path` exists on a volume with at least 1 GiB free. |

If `registry` is corrupt, the doctor fix is to back up and remove it and re-add
jobs. Your local destination files and their manifests under
`~/.local/share/sftpsync/jobs/<id>.json` are not deleted by removing the
registry, but re-adding a config creates a new job ID and a fresh manifest, so
treat existing files according to [Photos and verification](photos-and-verification.md).
Back up the registry before removing it so you can inspect or recover entries.

The Web UI **Diagnostics** view (`#/diagnostics`) shows the same report with
badges, details, **Copy fix**, **Re-run checks**, and **Copy report JSON**. It
never includes secret values, but the report includes paths and error text;
review before posting it.

## Web UI session and token problems

`sftpsync ui` listens on `127.0.0.1` only (literal loopback) and prints a
launch URL:

```text
http://127.0.0.1:<port>/#token=<bootstrap-token>
```

How the session works:

1. The bootstrap token is generated fresh for each `sftpsync ui` process and is
   valid for one exchange. The browser reads it from the URL fragment, clears
   the fragment from history, and posts it to `POST /api/session`.
2. The server consumes the token and creates an in-memory session keyed by an
   `HttpOnly`, `SameSite=Strict` cookie. The session lives only in that
   `sftpsync ui` process.
3. Write actions also require the session's CSRF token and an `Origin` header
   matching `http://127.0.0.1:<port>`.

Common problems:

- **Session expired.** The page shows **Session expired** with "Re-open the URL
  printed by `sftpsync ui`. The bootstrap token is single-use for this server
  process." Re-run `sftpsync ui` (or reopen the newly printed URL) to get a new
  token and session. Restarting `sftpsync ui` invalidates every previous
  session and token. A page reload in the same browser normally keeps working
  through the session cookie.
- **Copied URL without the fragment.** If you copy only
  `http://127.0.0.1:<port>/` without `#token=...`, the browser has no token and
  no session cookie yet. Copy the whole printed URL including the fragment, or
  run `sftpsync ui --no-open` and use the URL it prints.
- **`invalid Host header` (403).** The server checks the `Host` header equals
  `127.0.0.1:<port>`. Use the exact `127.0.0.1` IP address printed, not
  `localhost`, a LAN hostname, or a reverse proxy. The Web UI is same-machine
  only.
- **`invalid origin` (403) or `invalid csrf token` (403).** This happens when a
  write request comes from a different origin, a stale page, or a session
  created before the server restarted. Reload or reopen the current printed URL.
- **Port in use.** `sftpsync ui --port 8787` fails if the port is taken. Omit
  `--port` to let the OS choose a free port, or choose another value.
- **Cannot open browser.** Use `sftpsync ui --no-open`, then open the printed
  URL yourself.
- **Daemon unreachable in the UI.** The dashboard shows `sftpsyncd is not
  reachable` and keeps updating when the daemon returns. Start the daemon; see
  [Daemon not running or stale socket](#daemon-not-running-or-stale-socket).
- **Live updates paused — polling.** This banner appears when the event stream
  fails and the dashboard falls back to polling. The dashboard still updates;
  check the daemon and Web UI process if it persists.
- **Token in query string rejected.** `POST /api/session` rejects a `?token=`
  query parameter (`400`); the token must be sent in the request body or
  `Authorization` header after being read from the fragment.
- **Cookies blocked.** The session cookie must be accepted for `127.0.0.1`.
  Private browsing or browser settings that block cookies prevent the session
  from persisting.

## Missing Linux clipboard tools

The Linux tray's **Copy Error** writes the error text to the clipboard using
the first available program, in this order:

1. `wl-copy` (Wayland, from `wl-clipboard`)
2. `xclip -selection clipboard`
3. `xsel --clipboard --input`

If none is installed, the tray reports:

```text
copy error failed: no clipboard tool found: install wl-clipboard (wl-copy), xclip, or xsel
```

Install one for your session type:

```bash
# Debian/Ubuntu examples
sudo apt-get install wl-clipboard   # Wayland
sudo apt-get install xclip          # X11
sudo apt-get install xsel           # X11 alternative
```

Use the equivalent package for your distribution. The macOS menu-bar app uses
the built-in `pbcopy` and needs nothing extra. The Web UI's copy buttons use the
browser Clipboard API with a selection fallback; they do not depend on these
commands. If the browser blocks clipboard access, select the text and copy it
manually.

## Desktop notifications not appearing

- Notifications are sent only by `sftpsyncbar` (macOS) or `sftpsynctray` (Linux)
  while that app is running. The daemon and the Web UI do not send desktop
  notifications.
- Check the **Notifications** checkbox in the tray app menu. It is enabled at
  startup and toggled per run, not persisted.
- On Linux, install `notify-send` (for example `sudo apt-get install
  libnotify-bin` on Debian/Ubuntu, or the equivalent libnotify package for your
  distribution) and make sure a notification daemon is running. If the command
  is missing or fails, the tray logs `desktop notification failed: ...` to its
  stderr.
- Notifications fire when a job settles after a scan or download: a completion
  summary when there are no failures, or a failure summary with the latest
  error. A job that is idle throughout the poll does not notify.

## Other FAQ

**Does sftpsync delete files on the remote server?** No. It is pull-only; remote
files are left untouched. Local ordinary files are never deleted either. The
only local removals are temporary `.sftpsync-*` staging files older than 24
hours at job start, and a downloaded file's staging file after it is committed
or fails.

**Why did a file download again after I re-added the job?** Adding a config
creates a new job ID and a new manifest at `jobs/<id>.json`. The old manifest
is no longer associated with the job. Use `sftpsync reload <id>` for config
changes instead of removing and re-adding the job, and keep backups of
`~/.local/share/sftpsync/`. See
[Photos and verification](photos-and-verification.md#manifest-history-and-backups).

**Why was a file renamed or skipped?** A destination collision was resolved by
`sync.collision_policy`: `rename` adds `-2`, `-3`, and so on, `skip` leaves the
existing file, and `error` fails the file. See
[Collision policies](photos-and-verification.md#collision-policies).

**Why is a file not in a year/month folder?** Its capture date could not be
read from EXIF or container metadata, so it kept the remote directory structure
under `local_path`. See
[Supported metadata formats](photos-and-verification.md#supported-metadata-formats).

**Can I sync from several cameras, phones, or servers?** Yes. Add one job per
source. Jobs have independent configs, intervals, credentials, manifests, and
paused state.

**Does it work with any SFTP server?** Any SSH/SFTP server that allows the
configured user to read the remote path works. No push agent or extra service
is needed on the remote side.

**Is data sent to the cloud?** No. The only outbound connection is to the SFTP
server you configure. The daemon uses a Unix socket and the Web UI binds to
`127.0.0.1` only. There is no telemetry.

**Does it support Windows?** Not currently; macOS and Linux are supported.

**Where is Homebrew?** Homebrew packaging is tracked in issue #35 and is not
published yet. Use `install.sh` or build from source.

**Why does `sftpsync doctor` warn about `dev` version?** Locally built binaries
without release flags report `dev`; install a release or build with the release
version flag. This warning does not fail `doctor`.

**Can I stop the daemon with `sftpsync stop` on macOS?** It requests a graceful
shutdown, but the LaunchAgent's `KeepAlive` restarts it. Use `launchctl bootout`
or `sftpsync uninstall` to stop it persistently.

## Safe bug report checklist

Collect this information before opening an issue:

1. **What you were doing** — the command or UI action, the job config semantics
   (not the unredacted file), and what you expected to happen.
2. **Environment** — macOS or Linux version, architecture, install method
   (`install.sh` version/flags or source build), and whether you use
   `sftpsyncbar`, `sftpsynctray`, or the Web UI.
3. **Versions**:

   ```bash
   sftpsync version --json
   sftpsyncd --version
   ```

4. **Diagnostics report**:

   ```bash
   sftpsync doctor --json > doctor.json
   ```

   or use **Diagnostics** → **Copy report JSON** in the Web UI.
5. **Job status** (review before sharing; it contains paths and error text):

   ```bash
   sftpsync list --json
   sftpsync status <id> --json
   sftpsync history <id> --limit 50 --json
   ```

6. **Relevant log lines** — copy only the time window around the failure:

   ```bash
   sftpsync logs --lines 200
   ```

   On Linux with the systemd journal use
   `journalctl --user -u sftpsyncd -n 200 --no-pager`. In the Web UI, use
   **Logs** → **Copy snippet** or **Download .log**.
7. **A minimal config snippet** with secrets replaced by placeholders. Keep the
   structure and non-secret keys (host may be redacted to `example.com`), but
   replace passwords, passphrases, private keys, keychain values, and
   environment variable values.

Never include:

- A full config file that contains a plaintext `password:` or secret value.
- Contents of `password_file` or `passphrase_file`, private keys, or keychain
  secrets.
- Environment variable values used by `${ENV_VAR}`.
- Anything from `~/.ssh` beyond a public key fingerprint if asked.

The `doctor` report never includes secret values, but it does include local
paths, socket and log paths, job config paths, usernames in some errors, and
`SSH_AUTH_SOCK`. Status and logs include remote paths, hostnames, and error
messages. Review and redact anything you would rather not share before posting.

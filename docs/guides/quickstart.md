# Quick start

This page takes you from an install to a running job on macOS or Linux.

## Requirements

- macOS or Linux on amd64 or arm64.
- SSH access to an SFTP server.
- `curl` and `tar` for `install.sh`; `sha256sum` or `shasum` for checksum
  verification.
- Go 1.22 or newer only if you build from source.

## Install with install.sh

```bash
curl -fsSL https://raw.githubusercontent.com/r1chjames/sftp-sync/main/install.sh | bash
```

The script downloads the release archive for your OS and architecture,
verifies its SHA-256 checksum, and installs `sftpsync` and `sftpsyncd` into
`/usr/local/bin` by default. It prompts for `sudo` when the target directory is
not writable.

What else it does depends on the platform:

- On macOS it installs `sftpsyncbar.app` to `/Applications` when the release
  provides an app asset for your architecture, and registers a LaunchAgent so
  the daemon starts at login.
- On Linux it writes a systemd user unit when a systemd user session is
  available, then enables and starts it.

### Install options

Flags are passed after `-s --` when you pipe the script:

```bash
# Install into a directory you own instead of /usr/local/bin
curl -fsSL https://raw.githubusercontent.com/r1chjames/sftp-sync/main/install.sh | bash -s -- --prefix ~/.local/bin

# Skip the macOS menu-bar app
curl -fsSL https://raw.githubusercontent.com/r1chjames/sftp-sync/main/install.sh | bash -s -- --no-gui

# Skip the LaunchAgent or systemd user unit; start sftpsyncd yourself
curl -fsSL https://raw.githubusercontent.com/r1chjames/sftp-sync/main/install.sh | bash -s -- --no-service

# Install a specific release tag
curl -fsSL https://raw.githubusercontent.com/r1chjames/sftp-sync/main/install.sh | bash -s v0.1.11

# Show help without installing
curl -fsSL https://raw.githubusercontent.com/r1chjames/sftp-sync/main/install.sh | bash -s -- --help
```

| Option | Effect |
| --- | --- |
| `--prefix <dir>` | Install binaries into `<dir>` (default `/usr/local/bin`). A leading `~` is expanded. |
| `--no-gui` | Skip installing `sftpsyncbar.app` on macOS. |
| `--no-service` | Skip registering the macOS LaunchAgent or the Linux systemd user unit. |
| `-h`, `--help` | Print usage and exit. |
| `VERSION` positional argument | Release tag to install, for example `v0.1.11`; defaults to the latest release. |

Homebrew packaging is tracked in
[issue #35](https://github.com/r1chjames/sftp-sync/issues/35) and the tap
repository does not exist yet, so there is no Homebrew install today. Use
`install.sh` or build from source.

### Build from source

```bash
git clone https://github.com/r1chjames/sftp-sync
cd sftp-sync

go build -o sftpsyncd ./cmd/sftpsyncd
go build -o sftpsync  ./cmd/sftpsync
```

Binaries built locally without release flags report `dev` as their version:

```bash
./sftpsync version
./sftpsyncd --version
```

### macOS Gatekeeper and unsigned builds

macOS code signing and notarization are deferred pending Apple Developer ID
credentials ([issue #36](https://github.com/r1chjames/sftp-sync/issues/36)).
`install.sh` clears the quarantine attribute from `/Applications/sftpsyncbar.app`
after copying it. If macOS still blocks the app or a downloaded archive, right-click
the item and choose Open, or remove the quarantine attribute yourself:

```bash
xattr -dr com.apple.quarantine /Applications/sftpsyncbar.app
```

### Linux tray companion

`install.sh` installs the daemon, CLI, and Linux systemd user unit. The Linux
tray app (`sftpsynctray`) is built from source. It needs cgo and the GTK 3 and
Ayatana AppIndicator development headers (the same packages CI uses on
Ubuntu):

```bash
sudo apt-get install libgtk-3-dev libayatana-appindicator3-dev
CGO_ENABLED=1 go build -o sftpsynctray ./cmd/sftpsynctray
```

See [Services and logging](services-and-logging.md#linux-systemd-user-unit) for
running it and the daemon at login.

## Check the version

```bash
sftpsync version
sftpsync version --json
sftpsyncd --version
```

`sftpsync version` reads only the client binary and does not contact the daemon.
`sftpsync` and `sftpsyncd` are versioned together.

## Make sure the daemon is running

`install.sh` starts the service unless you passed `--no-service`. Confirm the
daemon is reachable:

```bash
sftpsync doctor
sftpsync list
```

If you skipped service registration, start the daemon in a terminal or through
your own service manager:

```bash
sftpsyncd
```

The daemon listens on the Unix socket
`~/.local/share/sftpsync/daemon.sock` with mode `0600`. It does not listen on a
TCP port. `sftpsync stop` asks the daemon to shut down gracefully.

If `sftpsync list` reports `cannot reach daemon (is it running?)`, see
[Troubleshooting](troubleshooting.md#daemon-not-running-or-stale-socket).

## Create your first job

A job points at one SFTP source and one local destination. You can create the
config with the interactive CLI, with the local Web UI wizard, or by writing
YAML yourself. The CLI and Web UI both write new configs to
`~/.config/sftpsync/jobs/<slug>.yaml` with mode `0600`.

### Option 1: interactive setup with sftpsync init

```bash
sftpsync init
```

The prompts ask for:

- An optional job name (shown in the CLI, tray, and Web UI).
- SFTP host, port (default `22`), and user.
- An authentication method: `agent`, `key`, `keychain`, or `password_file`.
  Plaintext passwords are not offered.
- Key path and optional passphrase file or keychain entry for `key`; a keychain
  reference for `keychain`; a secret file path for `password_file`.
- Remote path and local destination (default `~/Pictures/sftp-sync`).
- Photo organisation: `none`, `year`, `year_month` (default), or
  `year_month_day`.
- An extension preset: `photos`, `raw+jpeg`, `all`, or `custom`.
- Collision policy: `rename` (default), `skip`, or `error`.
- Poll interval (default `60s`).

Before saving, it runs a connection test and dry-run scan and reports the
remote file count, eligible count, and total bytes. If the test fails, you can
still choose to save the config. It then asks whether to add the job to the
running daemon:

- If the daemon is reachable, the job is added and its ID is printed.
- If the daemon is not reachable, the config is kept and the command prints
  `sftpsync add <path>` so you can add it later.

To add a saved config later:

```bash
sftpsync add ~/.config/sftpsync/jobs/my-job.yaml
```

### Option 2: local Web UI wizard

```bash
sftpsync ui
```

The command serves the embedded Web UI on `127.0.0.1` only, prints a URL with a
single-use bootstrap token, and opens it in your browser. Use `--no-open` to
skip opening the browser, or `--port <p>` to pick a port (the default `0` lets
the OS choose a free one):

```bash
sftpsync ui --no-open
sftpsync ui --port 8787 --no-open
```

Open the exact URL printed by the command:

```text
http://127.0.0.1:<port>/#token=<bootstrap-token>
```

The token is read from the URL fragment and exchanged for an in-memory session
cookie. It is single-use for that `sftpsync ui` process. The Web UI cannot be
reached from another machine, and it requires the `127.0.0.1` host; opening
`localhost` instead of `127.0.0.1` is rejected.

From the dashboard, select **Add Job** or open `#/jobs/new`. The wizard has
four steps:

1. **Connection & auth** — host, port, user, authentication method (SSH agent,
   private key with optional passphrase reference, password file, or password
   keychain), remote path, and local destination.
2. **Rules & schedule** — extensions and presets, folder structure, sidecar
   grouping, include and exclude globs, date bounds, collision policy,
   verification mode, poll interval, workers, attempts, bandwidth cap, and quiet
   hours.
3. **Test & preview** — **Run test** connects, walks the remote path, applies
   your rules and date bounds, and reports counts, sizes, destination
   writability, and free space. It writes nothing to the destination.
4. **Review & save** — review the settings and choose **Save and add job**.
   The config is written to `~/.config/sftpsync/jobs/<slug>.yaml` with mode
   `0600`, then added to the daemon. If `sftpsync ui` cannot reach the daemon,
   the config is still saved and the page shows `sftpsync add <path>`.

The wizard does not accept a plaintext `password:` field; use a secret
reference instead. Edit an existing job from its detail page or
`#/jobs/<id>/edit`; saving replaces the config and reloads the job in place,
keeping its ID, manifest, history, and paused state. Close `sftpsync ui` with
Ctrl-C when you are done.

### Option 3: write YAML and validate it

Copy the annotated example and edit it:

```bash
mkdir -p ~/.config/sftpsync/jobs
cp config.yaml.example ~/.config/sftpsync/jobs/my-job.yaml
chmod 600 ~/.config/sftpsync/jobs/my-job.yaml
```

Check it without contacting the daemon, run a connection dry run, then add it:

```bash
sftpsync validate ~/.config/sftpsync/jobs/my-job.yaml
sftpsync test ~/.config/sftpsync/jobs/my-job.yaml
sftpsync add ~/.config/sftpsync/jobs/my-job.yaml
```

See [Job recipes](recipes.md) for complete examples and
[SSH and credentials](ssh-and-credentials.md) for credential options.

## Check status and history

```bash
sftpsync list
sftpsync status
sftpsync status <id>
sftpsync history
sftpsync history <id> --outcome failed --limit 20
```

`list` prints one row per job with its ID, name, phase, config path, last sync
time, file count, batch summary, and latest error. `status` prints the detailed
view for every job or one job: phase, paused flag, last sync, last success,
files, eligible files, batch progress, byte progress, current file, and latest
error.

`history` shows recent per-file outcomes across all jobs, or for one job. Use
`--outcome imported|renamed|skipped|failed`, `--limit N` (default `100`), and
`--json` for machine-readable output.

Add `--json` to `list` and `status` as well. Commands exit `0` on success, `1`
when a request fails, and `2` for an invalid command line.

### Everyday commands

| Command | What it does |
| --- | --- |
| `sftpsync add <config-file>` | Submit a config file as a new job. |
| `sftpsync init` | Create a job config interactively, test it, and optionally add it. |
| `sftpsync validate [--json] <config-file>` | Validate a config file without contacting the daemon. |
| `sftpsync test [--json] <config-file>` | Validate, connect, and run a dry-run remote scan. |
| `sftpsync list [--json]` | List jobs and their status (alias `ls`). |
| `sftpsync status [<id>] [--json]` | Show status for all jobs or one job. |
| `sftpsync sync <id>` | Scan and download now. |
| `sftpsync pause <id>` | Stop starting new scans and downloads; persisted across restarts. |
| `sftpsync resume <id>` | Clear the paused state and scan immediately. |
| `sftpsync reload <id>` | Reload the job config in place, keeping its ID and manifest. |
| `sftpsync remove <id>` | Stop and remove a job from the daemon (alias `rm`). |
| `sftpsync stop` | Shut down the daemon gracefully. |
| `sftpsync logs [<id>] [-f] [--lines N]` | Show entries from the daemon log file, optionally for one job. |
| `sftpsync doctor [--json]` | Run read-only health checks on the daemon, socket, configs, and environment. |
| `sftpsync ui [--port <p>] [--no-open]` | Serve the local Web UI on `127.0.0.1`. |
| `sftpsync history [<id>] [--outcome <o>] [--limit N] [--json]` | Show recent transfer outcomes. |
| `sftpsync version [--json]` | Print the client version. |
| `sftpsync upgrade [--version <tag>] [--check]` | Upgrade from GitHub releases. |
| `sftpsync uninstall [--purge] [--yes]` | Remove the service, binaries, and app, or also data and config with `--purge`. |

Pausing a job stops it from starting new scans or downloads, while files already
copying finish and are committed atomically. A paused job stays paused across
daemon restarts. `sftpsync reload <id>` reloads config changes without
re-downloading everything or changing the job ID; see
[Job recipes](recipes.md#name-validate-test-and-reload).

## Upgrade

```bash
sftpsync upgrade --check
sftpsync upgrade
sftpsync upgrade --version v0.1.11
```

`upgrade` fetches the release metadata from GitHub, downloads the archive for
your OS and architecture, verifies its SHA-256 checksum, and atomically replaces
`sftpsync` and `sftpsyncd` in the directory of the running `sftpsync` binary. On
macOS it also updates `sftpsyncbar.app` when the app is installed and a release
asset is available. The command prints the restart command for your service:

```bash
# macOS LaunchAgent
launchctl kickstart -k gui/$(id -u)/com.r1chjames.sftpsyncd

# Linux systemd user service
systemctl --user restart sftpsyncd
```

## Uninstall

```bash
sftpsync uninstall
sftpsync uninstall --purge
sftpsync uninstall --purge --yes
```

`uninstall` asks the daemon to stop, removes the LaunchAgent or systemd user
unit, removes `sftpsyncbar.app` on macOS, and removes the `sftpsync` and
`sftpsyncd` binaries from their install directory. Data and config directories
are preserved unless you pass `--purge`, which deletes
`~/.local/share/sftpsync` and `~/.config/sftpsync` after confirmation. `--yes`
skips the purge confirmation prompt.

The Linux tray binary is built from source, so `uninstall` does not remove it;
delete `sftpsynctray` yourself if you built one. On macOS, if you enabled
**Launch at Login** in `sftpsyncbar`, turn it off in the app before uninstalling
so the separate `com.r1chjames.sftpsyncbar` LaunchAgent is removed as well.

## Companion tray apps

Both companion apps show live job status, poll every second while a job is
scanning or downloading and every 30 seconds while idle, and offer per-job
controls: Pause or Resume, Sync Now, open the destination, Copy Error, and
Remove Job. Each job shows its phase, file progress, byte percentage, current
file, last success time, and latest error. The apps paginate jobs in groups of
ten and show page labels when there are more.

### macOS menu-bar app (sftpsyncbar)

`install.sh` installs `/Applications/sftpsyncbar.app` unless you pass
`--no-gui`. The app starts `sftpsyncd` if it is not running and shows the
overall state in the menu-bar title: a percentage while downloading, or paused
and warning markers. The menu includes:

- **Open Dashboard…** and **Add Job (Web Wizard)…** (both launch `sftpsync ui`)
- **Add Job from YAML…** with a native file chooser
- **Stop All Syncs**, **Start Daemon**, and **Refresh Status**
- **Open Daemon Log**
- **Notifications**, **Check for Updates**, and **Launch at Login**
- **Quit**

**Launch at Login** writes `~/Library/LaunchAgents/com.r1chjames.sftpsyncbar.plist`,
separate from the daemon's LaunchAgent. See
[Services and logging](services-and-logging.md#macos-launchagent).

### Linux tray companion (sftpsynctray)

Build `sftpsynctray` from source as shown above, install any missing GTK 3 and
Ayatana AppIndicator runtime libraries for your desktop, and run it in your
graphical session. It uses the same presentation and polling logic as the macOS
app, with **Open Dashboard…**, **Open Daemon Log**, **Refresh Status**,
**Notifications**, per-job controls, and **Quit**. It does not start or stop the
daemon; manage the daemon with the systemd user unit or run `sftpsyncd`
directly. On Linux, **Open Destination** uses `xdg-open` and **Copy Error**
looks for `wl-copy`, `xclip`, or `xsel`; see
[Troubleshooting](troubleshooting.md#missing-linux-clipboard-tools).

## Data and config paths

| Path | Contents |
| --- | --- |
| `~/.config/sftpsync/jobs/` | Job configs created by `sftpsync init` and the Web UI wizard. |
| `~/.local/share/sftpsync/registry.json` | Registered jobs and durable paused state. |
| `~/.local/share/sftpsync/jobs/<id>.json` | Per-job sync manifest. |
| `~/.local/share/sftpsync/jobs/<id>.history.jsonl` | Per-job transfer history. |
| `~/.local/share/sftpsync/daemon.sock` | Unix socket while the daemon is running (mode `0600`). |
| `~/.local/share/sftpsync/sftpsyncd.log` | Unified daemon log path (`.1` is the rotated backup). |
| `~/.local/share/sftpsync/menubar-prefs.json` | Menu-bar update-check preferences. |

The daemon assigns each job its own manifest at
`~/.local/share/sftpsync/jobs/<id>.json` and ignores `state_path` in the job
config. See [Photos and verification](photos-and-verification.md#manifest-history-and-backups)
for backup and migration guidance.

# Services and logging

The daemon (`sftpsyncd`) is a long-running process that reads jobs from the
registry and syncs them. The CLI (`sftpsync`) and Web UI talk to it over the
Unix socket `~/.local/share/sftpsync/daemon.sock` (mode `0600`); the daemon does
not listen on TCP. This page covers running the daemon as a service on macOS and
Linux, daemon log flags, the daemon log file, `sftpsync logs`, desktop
notifications, and the Web UI Logs and Diagnostics views.

## macOS LaunchAgent

`install.sh` registers a per-user LaunchAgent at:

```text
~/Library/LaunchAgents/com.r1chjames.sftpsyncd.plist
```

The plist has label `com.r1chjames.sftpsyncd`, starts at login (`RunAtLoad`),
restarts when it exits (`KeepAlive`), and writes stdout and stderr to the
unified log path:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN"
  "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>com.r1chjames.sftpsyncd</string>
    <key>ProgramArguments</key>
    <array>
        <string>/usr/local/bin/sftpsyncd</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <true/>
    <key>StandardOutPath</key>
    <string>/Users/yourname/.local/share/sftpsync/sftpsyncd.log</string>
    <key>StandardErrorPath</key>
    <string>/Users/yourname/.local/share/sftpsync/sftpsyncd.log</string>
</dict>
</plist>
```

`install.sh` fills in the actual install prefix and home directory. If you
installed to a different `--prefix`, the `ProgramArguments` path matches that
prefix.

Manage the LaunchAgent with `launchctl`:

```bash
# Show the service state
launchctl print gui/$(id -u)/com.r1chjames.sftpsyncd

# Restart the daemon
launchctl kickstart -k gui/$(id -u)/com.r1chjames.sftpsyncd

# Stop and unload the daemon until the next bootstrap/login
launchctl bootout gui/$(id -u) ~/Library/LaunchAgents/com.r1chjames.sftpsyncd.plist

# Load and start it again
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.r1chjames.sftpsyncd.plist
```

`sftpsync stop` asks the daemon to shut down gracefully through the API. Because
the LaunchAgent has `KeepAlive` set, launchd starts it again; use `bootout` or
uninstall when you want it to stay stopped.

### macOS menu-bar Launch at Login

The menu-bar app's **Launch at Login** checkbox writes a separate plist at
`~/Library/LaunchAgents/com.r1chjames.sftpsyncbar.plist` with label
`com.r1chjames.sftpsyncbar`, starting
`/Applications/sftpsyncbar.app/Contents/MacOS/sftpsyncbar` at login. It does
not affect the daemon's plist. Toggling **Launch at Login** off unloads and
removes that plist.

`sftpsync uninstall` removes the daemon LaunchAgent and the app bundle; it does
not remove the app's Launch at Login plist. Turn **Launch at Login** off in the
app before uninstalling, or remove
`~/Library/LaunchAgents/com.r1chjames.sftpsyncbar.plist` and boot it out:

```bash
launchctl bootout gui/$(id -u) ~/Library/LaunchAgents/com.r1chjames.sftpsyncbar.plist
rm ~/Library/LaunchAgents/com.r1chjames.sftpsyncbar.plist
```

## Linux systemd user unit

When a systemd user session is available, `install.sh` writes:

```text
~/.config/systemd/user/sftpsyncd.service
```

with this content:

```ini
[Unit]
Description=sftpsync daemon
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/sftpsyncd
Restart=on-failure

[Install]
WantedBy=default.target
```

It then runs `systemctl --user daemon-reload` and
`systemctl --user enable --now sftpsyncd`. If no systemd user session is
available, the script skips service installation and prints the manual start
command. Use `--no-service` to skip it intentionally.

Manage and inspect the service:

```bash
systemctl --user status sftpsyncd
systemctl --user start sftpsyncd
systemctl --user stop sftpsyncd
systemctl --user restart sftpsyncd
systemctl --user enable --now sftpsyncd
systemctl --user disable --now sftpsyncd
systemctl --user daemon-reload

# Follow the daemon log in the journal
journalctl --user -u sftpsyncd -f

# Show recent lines
journalctl --user -u sftpsyncd -n 200 --no-pager
```

A systemd user service normally starts when you log in. To keep it running
without an interactive login, enable lingering for your user:

```bash
loginctl enable-linger "$USER"
```

The unit has `Restart=on-failure`; a clean stop with `sftpsync stop` (exit
status `0`) does not restart it.

### Linux tray companion

`install.sh` and release archives do not install the Linux tray app. Build
`sftpsynctray` from source in your graphical session:

```bash
sudo apt-get install libgtk-3-dev libayatana-appindicator3-dev
CGO_ENABLED=1 go build -o sftpsynctray ./cmd/sftpsynctray
./sftpsynctray
```

It needs GTK 3 and Ayatana AppIndicator runtime libraries and a desktop tray
host. The tray shows live status and per-job controls, opens the dashboard by
running `sftpsync ui`, opens the daemon log, and sends desktop notifications. It
does not start or stop the daemon; use the systemd user unit for that. On Linux,
**Open Destination** uses `xdg-open` and **Copy Error** requires `wl-copy`,
`xclip`, or `xsel`; see
[Troubleshooting](troubleshooting.md#missing-linux-clipboard-tools).

## Daemon log flags

`sftpsyncd` accepts two logging flags:

| Flag | Default | Values |
| --- | --- | --- |
| `--log-format` | `text` | `text` or `json` |
| `--log-level` | `info` | `debug`, `info`, `warn`, or `error` |

Examples:

```bash
sftpsyncd --log-format json --log-level debug
sftpsyncd --log-level warn
sftpsyncd --version
```

An invalid value prints an error and exits with status `2`. Extra positional
arguments are rejected. `--version` or `-version` prints the daemon version and
exits before reading the registry, opening the socket, or starting jobs.

To change flags for a service:

- macOS LaunchAgent: edit the plist `ProgramArguments` array and add the flag
  and value as separate string entries, then run
  `launchctl bootout` and `launchctl bootstrap` (or `launchctl kickstart -k`).
- Linux systemd user unit: edit `ExecStart` in
  `~/.config/systemd/user/sftpsyncd.service` or use a drop-in
  (`systemctl --user edit sftpsyncd`), then run
  `systemctl --user daemon-reload && systemctl --user restart sftpsyncd`.

`debug` produces more detail and more log volume. `json` emits one JSON object
per line, which the Web UI Logs view and `sftpsync logs` both read.

## Daemon log file and rotation

The canonical daemon log path is:

```text
~/.local/share/sftpsync/sftpsyncd.log
```

How it is written depends on how the daemon is started:

- **macOS LaunchAgent:** launchd redirects stdout and stderr to this file.
- **`sftpsyncbar` starting the daemon:** the menu-bar app opens this same file.
  When it opens the file, it rotates an existing log of at least 10 MiB to
  `sftpsyncd.log.1` before appending.
- **Linux systemd user unit:** the default unit does not set `StandardOutput` or
  `StandardError`, so output goes to the systemd journal. Use
  `journalctl --user -u sftpsyncd -f` to read it.
- **Foreground `sftpsyncd`:** logs go to the terminal's stderr.

The daemon itself logs to stderr and does not write or rotate the file on its
own. `sftpsync logs`, the Web UI Logs view, and the Web UI Diagnostics view all
read `~/.local/share/sftpsync/sftpsyncd.log`; if that file does not exist,
`sftpsync logs` reports:

```text
log file not found: /home/you/.local/share/sftpsync/sftpsyncd.log (start the daemon to create it)
```

and the Web UI shows that no daemon log exists yet.

If the log file is over 10 MiB, `sftpsync doctor` warns in the `log_file` check
and suggests restarting the daemon or removing the log. To rotate it manually,
stop the daemon, move the file, and start it again:

```bash
mv ~/.local/share/sftpsync/sftpsyncd.log ~/.local/share/sftpsync/sftpsyncd.log.1
```

Then start the daemon through its service or from `sftpsyncbar`, which rotates
automatically when it opens an oversize log.

To write logs to the unified file on Linux under systemd, add explicit output
paths with a drop-in (`systemctl --user edit sftpsyncd`) and restart:

```ini
[Service]
StandardOutput=append:/home/yourname/.local/share/sftpsync/sftpsyncd.log
StandardError=append:/home/yourname/.local/share/sftpsync/sftpsyncd.log
```

Use your actual absolute home path. systemd does not rotate this file for you;
manage its size or rely on the journal instead.

## sftpsync logs

```bash
sftpsync logs
sftpsync logs <id>
sftpsync logs --lines 200
sftpsync logs <id> -f
sftpsync logs --lines 50 <id>
```

- With no job ID, it prints the last 100 entries from the log file. Use
  `--lines N` to choose the count (`N` must be at least 1) and `-f` to follow
  appended lines until Ctrl-C. Flags work before or after the optional job ID.
- With a job ID, it keeps only lines tagged with that job: JSON log records with
  `"job_id":"<id>"`, or text lines containing `job_id=<id>` or `job <id>`.
  Untagged lines are left out when filtering by job. Some daemon messages are
  untagged, so run `sftpsync logs` without an ID to see them all.
- `-f` notices when the file shrinks or is replaced (for example after
  rotation) and resumes from the start.
- It reads the file only; on Linux systemd journald, use `journalctl --user -u
  sftpsyncd -f` instead.

## Web UI Logs and Diagnostics views

Run `sftpsync ui` and open the printed `127.0.0.1` URL. See
[Quick start](quickstart.md#option-2-local-web-ui-wizard) for session and token
handling.

### Logs

The **Logs** view (`#/logs`, or **View logs for this job** from a job detail
page, which opens `#/logs?job=<id>`) reads the same daemon log file. It offers:

- **Job** filter (all jobs or one job ID), **Level** filter (All levels, Info,
  Warn, Error, Debug), and **Lines** count (100, 250, 500, or 1000).
- **Auto-refresh (2s)** while the tab is visible, plus **Refresh**.
- **Copy snippet** (browser clipboard) and **Download .log** for a file named
  `sftpsync-logs-<all-or-job>-<timestamp>.log`.
- The log path is shown above the viewer. If the file is missing, the view says
  no daemon log exists yet at that path.

Job filtering matches log records tagged with the job ID; untagged daemon lines
appear only under **All jobs**. Level detection understands JSON records
(`"level": "info"`), text records (`level=info`), and bracketed levels.

### Diagnostics

The **Diagnostics** view (`#/diagnostics`) runs the same nine read-only checks as
`sftpsync doctor` and shows each check with an OK, WARN, or FAIL badge, detail
text, and a suggested fix when there is one. It includes:

- **Re-run checks** to refresh the report.
- **Copy fix** for a single suggested command.
- **Copy report JSON** for the full report, useful for scripting or a bug
  report.
- A summary line with the version and counts of ok, warning, and failure checks.

Diagnostics never include secret values. The checks are described in
[Troubleshooting](troubleshooting.md#doctor-and-web-ui-diagnostics). The report
includes filesystem paths, config paths, and error strings, so review it before
sharing publicly.

## Desktop notifications

Desktop notifications are sent by the companion tray app (`sftpsyncbar` on
macOS, `sftpsynctray` on Linux) while it is running. The daemon and the Web UI do
not send notifications themselves.

The app notifies when a job settles after a scan or download:

- A completion notification summarizes imported, skipped, and failed counts and
  names the local destination, when the batch has no failures.
- A failure notification includes the failed count and the latest error.

On macOS notifications use `osascript` (`display notification`). On Linux they
use `notify-send --app-name=sftpsync --urgency=normal|critical`; install the
`notify-send` binary and run a notification daemon in your desktop session, or
notification failures are logged to the tray app's stderr and no banner appears.

Each tray app has a **Notifications** checkbox, enabled at startup. Toggling it
applies for that run of the app and is not persisted across restarts.

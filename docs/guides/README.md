# sftpsync user guides

These guides cover installing sftpsync, creating and tuning jobs, SSH
credentials, photo organisation and verification, running the daemon as a
service, and fixing common problems. Every command, flag, config key, and path
below matches the binaries and config loader in this repository.

| Guide | What it covers |
| --- | --- |
| [Quick start](quickstart.md) | Install with `install.sh`, create a first job with `sftpsync init` or the local Web UI wizard, check status, upgrade, uninstall, and run the tray companions. |
| [Job recipes](recipes.md) | Copy-paste YAML recipes for a NAS, a Raspberry Pi or home server, a phone SFTP app, initial backfills with date ranges and globs, bandwidth caps, quiet hours, names, reloads, and dry runs. |
| [SSH and credentials](ssh-and-credentials.md) | SSH keys, `~/.ssh/config`, `known_hosts` verification, `ssh-agent`, secret files, OS keychain entries, `${ENV_VAR}`, and file permissions. |
| [Photos and verification](photos-and-verification.md) | EXIF folder structures, supported capture-date formats, RAW+JPEG and Live Photo grouping, collision policies, verification modes, and manifest backup and migration. |
| [Services and logging](services-and-logging.md) | macOS LaunchAgent and Linux systemd user unit, daemon log flags, the unified log file and rotation, `sftpsync logs`, desktop notifications, and the Web UI Logs and Diagnostics views. |
| [Troubleshooting](troubleshooting.md) | Symptom-to-fix table, FAQ, `sftpsync doctor`, `sftpsync validate` and `sftpsync test`, Web UI session issues, missing Linux clipboard tools, and a safe bug-report checklist. |

## Platform notes

- sftpsync supports macOS and Linux. Windows is not supported.
- The macOS menu-bar app (`sftpsyncbar`) is installed by `install.sh`. The
  Linux tray companion (`sftpsynctray`) is built from source.
- Homebrew packaging is tracked in
  [issue #35](https://github.com/r1chjames/sftp-sync/issues/35) and is not
  published yet. Use [`install.sh`](../../install.sh) or build from source.
- macOS code signing and notarization are deferred pending Apple Developer ID
  credentials ([issue #36](https://github.com/r1chjames/sftp-sync/issues/36)).
  See the [quick start](quickstart.md#macos-gatekeeper-and-unsigned-builds) for
  the quarantine workaround.
- The annotated reference config lives in
  [`config.yaml.example`](../../config.yaml.example).

Start with the [quick start](quickstart.md) if this is your first job, or go
straight to [Troubleshooting](troubleshooting.md) if something is not working.

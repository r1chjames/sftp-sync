# Security policy

## Supported versions

Security fixes are made on the latest release line. Please reproduce issues on
the latest tagged release from
[GitHub releases](https://github.com/r1chjames/sftp-sync/releases) before
reporting.

| Version | Supported |
| --- | --- |
| Latest release (v0.1.x / v0.2.x) | Yes |
| Older releases | No |

## Security model

sftpsync is local-first by design. See [CLAUDE.md](CLAUDE.md) and the
[SSH and credentials guide](docs/guides/ssh-and-credentials.md) for the full
details.

- **Unix socket only (`0600`).** The daemon (`sftpsyncd`) communicates with the
  CLI and tray apps over HTTP on `~/.local/share/sftpsync/daemon.sock`, created
  with mode `0600`. It does not listen on TCP.
- **Loopback-only Web UI.** `sftpsync ui` binds to the literal loopback address
  `127.0.0.1` and opens with a single-use token for that `sftpsync ui`
  process. Authenticated requests carry a session cookie, and state-changing
  requests require a CSRF token. It is not reachable from other machines.
- **Host-key verification.** SFTP host keys are verified against
  `~/.ssh/known_hosts` by default. `sftp.insecure_ignore_host_key: true` disables
  this check and is not recommended.
- **Secret handling.** Credentials can come from a password file, the OS
  keychain (macOS Keychain or Linux Secret Service), `${ENV_VAR}` expansion, a
  private key file, or ssh-agent. Plaintext passwords in config files or shell
  history are discouraged; config files hold secret references rather than
  secret values.
- **Atomic writes.** Downloads are written to a temporary staging file and
  committed with a rename. Partial files are never moved into place.
- **Manifest and registry writes.** State files are written atomically with a
  temp file and rename.
- **No telemetry or cloud services.** The only outbound connection is to the
  SFTP server configured for a job; the Web UI loads no external assets.

## What not to include in public issues

Do not paste any of the following into a GitHub issue, pull request, or
discussion:

- SFTP passwords, passphrases, private keys, or SSH agent details.
- Contents of password or passphrase files, keychain entries, or environment
  variables holding secrets.
- Real host names, usernames, or paths you consider sensitive (redact them).
- Tokens, session cookies, Web UI URLs containing tokens, or contents of
  `daemon.sock` requests.
- Full config files containing real credentials. Replace values with
  placeholders or redact lines.

`sftpsync doctor --json` is read-only and useful for bug reports, but review its
output for host names or paths before posting and redact anything sensitive.

## Reporting a vulnerability

Report vulnerabilities privately through GitHub Security Advisories:

<https://github.com/r1chjames/sftp-sync/security/advisories/new>

Please include:

- the sftpsync version (`sftpsync version`) and OS/architecture,
- a description of the issue and its impact,
- steps to reproduce, with secrets and sensitive paths redacted,
- any relevant logs with sensitive values removed.

Do not open a public issue for a suspected vulnerability. You will receive a
response through the advisory thread once the report has been reviewed.

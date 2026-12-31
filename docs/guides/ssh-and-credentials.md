# SSH and credentials

This guide covers SSH keys, `~/.ssh/config`, host-key verification, `ssh-agent`,
secret files, OS keychain entries, environment expansion, and file permissions.
For the config keys themselves, see
[Job recipes](recipes.md#configuration-reference).

## How authentication is chosen

sftpsync builds the authentication methods it can use from the job config:

- **Password source** — one of `sftp.password`, `sftp.password_file`, or
  `sftp.password_keychain`. Set only one of these; validation rejects
  conflicting sources.
- **Private key** — `sftp.key_path`, optionally with one of
  `sftp.passphrase_file` or `sftp.passphrase_keychain` for an encrypted key. Set
  at most one passphrase source.
- **ssh-agent** — added when `SSH_AUTH_SOCK` is set and the agent socket can be
  dialed. No config credential key is needed.

Available methods are offered to the SSH server. If none is available, the
connection fails with:

```text
connect: auth: no auth method available: set sftp.password, sftp.key_path, or ensure ssh-agent is running (SSH_AUTH_SOCK)
```

Plaintext passwords in `sftp.password` are discouraged. `sftpsync validate` and
`sftpsync doctor` warn about a plaintext password, `sftpsync init` does not
offer password authentication, and the Web UI refuses to save a plaintext
password. Use a key, `ssh-agent`, `${ENV_VAR}`, a secret file, or the OS
keychain instead.

## SSH keys (ed25519)

Generate a key if you do not have one (use a passphrase or leave it empty):

```bash
ssh-keygen -t ed25519 -f ~/.ssh/id_ed25519 -C "sftpsync"
```

Install the public key on the SFTP server:

```bash
ssh-copy-id -i ~/.ssh/id_ed25519.pub user@host
```

Or add the contents of `~/.ssh/id_ed25519.pub` to the server's
`~/.ssh/authorized_keys`.

Reference the private key in your job config:

```yaml
sftp:
  host: photos.example.com
  port: 22
  user: myuser
  key_path: ~/.ssh/id_ed25519
  remote_path: /photos
```

`~` in `key_path` is expanded by the daemon for its own user. Set private key
permissions to `0600`:

```bash
chmod 600 ~/.ssh/id_ed25519
```

### Passphrase-protected keys

If the key is encrypted and neither passphrase reference is set, the connection
fails with:

```text
connect: auth: encrypted private key /path/to/key requires a passphrase; set sftp.passphrase_file or sftp.passphrase_keychain, or add the key to ssh-agent
```

Choose one:

```yaml
sftp:
  key_path: ~/.ssh/id_ed25519
  passphrase_file: ~/.config/sftpsync/id_ed25519-passphrase
```

or

```yaml
sftp:
  key_path: ~/.ssh/id_ed25519
  passphrase_keychain: sftpsync/work-key
```

To use `ssh-agent` instead, add the key to the agent and omit `key_path`. If
`key_path` is set to an encrypted key and no passphrase is configured, the
daemon stops at the key passphrase error before trying the agent.

## Using ~/.ssh/config

When a job connects, the daemon reads `~/.ssh/config` and resolves the
`sftp.host` value as an alias. It understands these directives:

- `Host` blocks with aliases, shell-style wildcards (`*` and `?`), and negation
  (`!pattern`).
- `HostName`
- `Port`
- `User`
- `IdentityFile`

Example:

```sshconfig
Host nas
    HostName 192.168.1.20
    Port 2222
    User photos
    IdentityFile ~/.ssh/id_ed25519

Host *.example.com
    User photos

Host *.internal.example.com !skip.internal.example.com
    IdentityFile ~/.ssh/id_ed25519_work
```

Then set `sftp.host` to the alias:

```yaml
sftp:
  host: nas
  port: 22
  user: photos
  remote_path: /photo
```

Resolution details:

- `HostName` replaces `sftp.host` for the connection. Host-key verification uses
  that resolved name (and the resolved port) against `~/.ssh/known_hosts`.
- `Port` from `~/.ssh/config` is used when `sftp.port` is omitted or `22`. A
  non-22 `sftp.port` in the job config wins.
- `IdentityFile` entries are collected from all matching blocks in order, with
  `~` expanded. The first existing file is used when `sftp.key_path` is empty.
- `User` from `~/.ssh/config` is used only when `sftp.user` is empty. Validation
  currently requires `sftp.user`, so set your SSH user in the job config.
- Patterns are matched case-insensitively. Later matching blocks do not override
  a value already supplied by an earlier matching block, except that every
  matching `IdentityFile` is collected.

This is a focused parser for the directives above, not the complete OpenSSH
config grammar. Directives such as `Include`, `Match`, `ProxyJump`,
`ProxyCommand`, `UserKnownHostsFile`, and `HostKeyAlias` are not applied. If
your SSH setup depends on them, use the resolved hostname/port in the job config
or establish the connection another way.

## Host-key verification and known_hosts

By default, sftpsync verifies the server's host key against
`~/.ssh/known_hosts`. That path is fixed; there is no config field to point at a
different known_hosts file. The file must exist before a connection can
succeed.

### Inspect and add host keys

Look up an existing entry and its fingerprint:

```bash
ssh-keygen -F photos.example.com -l
```

For a non-default port, known_hosts stores the host as `[host]:port`:

```bash
ssh-keygen -F '[nas.example.com]:2222' -l
```

Print fingerprints for the whole file:

```bash
ssh-keygen -lf ~/.ssh/known_hosts
```

Compare the fingerprint with the server's own key out of band (on the server
itself, or through the hosting provider's console). On a Linux server the
host keys usually live under `/etc/ssh`:

```bash
ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub
```

Once you have verified the fingerprint, add the host key to your known_hosts
file. `-H` hashes host names in the file, which `sftpsync` reads correctly:

```bash
mkdir -p ~/.ssh
ssh-keyscan -H photos.example.com >> ~/.ssh/known_hosts
```

For a non-default port:

```bash
ssh-keyscan -H -p 2222 nas.example.com >> ~/.ssh/known_hosts
```

The daemon does not ask interactively to trust a key. Run
`sftpsync test <config-file>` or `sftpsync sync <id>` again after updating
`known_hosts`.

### Unknown host key

The first connection to an unlisted host fails with a message like:

```text
host key: unknown host key for photos.example.com (ssh-ed25519, SHA256:...); verify this fingerprint out-of-band, then trust it with: ssh-keyscan photos.example.com >> ~/.ssh/known_hosts
```

For a non-default port, the suggested command adds `-p <port>`. Verify the
fingerprint out of band, set up `known_hosts` as above, and retry. If
`~/.ssh/known_hosts` does not exist at all, the error is:

```text
host key: loading known_hosts (...): ... — add the host first with `ssh-keyscan`
```

### Changed host key (mismatch warning)

If a host is already listed with a different key, the connection fails with a
mismatch error and a MITM warning:

```text
host key: host key MISMATCH for photos.example.com (ssh-ed25519, presented SHA256:...); expected /home/me/.ssh/known_hosts:12 (ssh-ed25519 SHA256:...); warning: possible MITM attack
```

Do not disable verification to get past this. Handle it as a possible security
problem:

1. Confirm whether the server was legitimately reinstalled, rekeyed, or
   replaced. Verify the new fingerprint out of band against the server console
   or hosting provider.
2. If the key change is legitimate, remove the stale entry and add the new key:

   ```bash
   ssh-keygen -R photos.example.com
   # Non-default port:
   ssh-keygen -R '[nas.example.com]:2222'

   ssh-keyscan -H photos.example.com >> ~/.ssh/known_hosts
   # Non-default port:
   ssh-keyscan -H -p 2222 nas.example.com >> ~/.ssh/known_hosts
   ```

3. If the change is not expected, stop and investigate the network path, DNS,
   and server. A changed host key can indicate a machine-in-the-middle attack.

`insecure_ignore_host_key: true` disables verification and prints
`WARNING: host key verification is disabled` to stderr on connect. Do not use it
in production. If you use it temporarily for debugging on a trusted network,
remove it once the host key is verified.

## ssh-agent

If `SSH_AUTH_SOCK` is set and the agent socket is reachable, sftpsync offers the
agent's keys automatically. Load your key into the agent:

```bash
eval "$(ssh-agent -s)"
ssh-add ~/.ssh/id_ed25519
ssh-add -l
```

Then omit `password`, `password_file`, `password_keychain`, `key_path`, and
passphrase references from the job config:

```yaml
sftp:
  host: photos.example.com
  port: 22
  user: myuser
  remote_path: /photos
```

If the daemon runs as a service, it sees the service's environment, not your
interactive shell's `SSH_AUTH_SOCK`. Check with `sftpsync doctor`:

- `ssh_agent` is `OK` when `SSH_AUTH_SOCK` is set and is a socket.
- It `WARN`s when `SSH_AUTH_SOCK` is unset, stale, or not a socket. The daemon
  still runs; key or password authentication can work without the agent.

If the service cannot see the agent, use a key file with optional passphrase
references, a password file, or a keychain reference instead, or start the
service with the agent socket in its environment. See
[Services and logging](services-and-logging.md) for LaunchAgent and systemd
user unit configuration.

## Password and passphrase files

`password_file` and `passphrase_file` point at plain text files. At most one
trailing newline (`\n` or `\r\n`) is stripped when read. `~` and complete
`${ENV_VAR}` references in the paths are expanded.

```bash
mkdir -p ~/.config/sftpsync
chmod 700 ~/.config/sftpsync
printf '%s' 'your-password' > ~/.config/sftpsync/nas-password
chmod 600 ~/.config/sftpsync/nas-password
```

```yaml
sftp:
  host: nas.example.com
  port: 22
  user: photos
  password_file: ~/.config/sftpsync/nas-password
  remote_path: /volume1/photo
```

For an encrypted key:

```bash
printf '%s' 'your-key-passphrase' > ~/.config/sftpsync/id_ed25519-passphrase
chmod 600 ~/.config/sftpsync/id_ed25519-passphrase
```

```yaml
sftp:
  key_path: ~/.ssh/id_ed25519
  passphrase_file: ~/.config/sftpsync/id_ed25519-passphrase
```

`sftpsync validate` and `sftpsync doctor` check the permissions of the config
file, not secret files. Set secret files to `0600` yourself.

## OS keychain and Secret Service

`password_keychain` and `passphrase_keychain` store a reference, not a secret.
The reference format is `service/account`. If you omit the slash, the service
defaults to `sftpsync` and the whole value is the account. Both parts must be
non-empty. Keychain lookup is supported on macOS and Linux.

```yaml
sftp:
  password_keychain: sftpsync/photos
```

This splits into service `sftpsync` and account `photos`. The daemon looks it up
with:

- macOS: `security find-generic-password -w -s sftpsync -a photos`
- Linux: `secret-tool lookup service sftpsync account photos`

Add the entry on macOS:

```bash
read -rsp 'SFTP password: ' pw
security add-generic-password -s sftpsync -a photos -w "$pw"
unset pw
```

Add the entry on Linux (the command reads the secret from standard input; the
`secret-tool` binary comes from libsecret-tools/libsecret packages on common
distributions, and a Secret Service provider must be running in your desktop
session):

```bash
read -rsp 'SFTP password: ' pw
printf '%s' "$pw" | secret-tool store --label="sftpsync photos" service sftpsync account photos
unset pw
```

For an encrypted key passphrase, use `passphrase_keychain` with the same
reference scheme:

```yaml
sftp:
  key_path: ~/.ssh/id_ed25519
  passphrase_keychain: sftpsync/photos-key
```

Store that entry with service `sftpsync` and account `photos-key`. On Linux a
missing `secret-tool` or a missing entry produces:

```text
connect: auth: password: lookup password keychain: keychain lookup failed for sftpsync/photos using secret-tool
```

The Web UI's **Password keychain** option sets `password_keychain`. The Web UI
shows reference paths, key paths, and keychain names in the editor but never
returns secret file contents, key material, or keychain values to the browser.

## Environment variables: ${ENV_VAR}

`${ENV_VAR}` expansion applies to three fields:

- `sftp.password`
- `sftp.password_file` (the path)
- `sftp.passphrase_file` (the path)

Only complete `${NAME}` references are expanded. `$NAME` without braces is
left as literal text. If a referenced variable is not set, config loading fails
with:

```text
sftp.password: environment variable SFTP_PASSWORD is not set
```

Example:

```yaml
sftp:
  host: photos.example.com
  port: 22
  user: myuser
  password: "${SFTP_PASSWORD}"
  remote_path: /photos
```

A `password` that uses `${ENV_VAR}` does not trigger the plaintext password
warning; a literal plaintext password does. `password_keychain`,
`passphrase_keychain`, and `key_path` are not environment-expanded in the config
loader.

Remember that a service sees its own environment. Exporting `SFTP_PASSWORD` in
your terminal does not set it for a LaunchAgent or systemd user unit. Set it in
the service's environment, for example:

- macOS LaunchAgent: an `EnvironmentVariables` dictionary in the plist.
- Linux systemd user unit: `Environment=SFTP_PASSWORD=...` or
  `EnvironmentFile=/path/to/env` in the unit or a systemd drop-in.

If you change the service environment, reload or restart the daemon.

## File permissions

- New configs written by `sftpsync init` and the Web UI are created with mode
  `0600` inside `~/.config/sftpsync/jobs/` (directory `0700`).
- `sftpsync validate` and `sftpsync doctor` warn when a config file is readable
  by group or other users. Restrict it:

  ```bash
  chmod 600 ~/.config/sftpsync/jobs/my-job.yaml
  ```

- Secret files (`password_file`, `passphrase_file`) and private keys should be
  `0600`, inside a directory the daemon user owns and can traverse.
- The daemon socket `~/.local/share/sftpsync/daemon.sock` is created with mode
  `0600`. `sftpsync doctor` reports a failure if its permissions are not `0600`
  and suggests `chmod 600`; starting the daemon recreates the socket with mode
  `0600`.
- The Web UI listens on `127.0.0.1` only and does not change the daemon's
  Unix-socket-only design.

For errors caused by host keys, passphrases, agents, or permissions, see
[Troubleshooting](troubleshooting.md).

## Summary

<!-- What does this PR change and why? Link the issue: Closes #NN. -->

## Verification

- [ ] `gofmt -l .` reports no files
- [ ] `go vet ./...`
- [ ] `go test ./...`
- [ ] Tray/menu-bar builds checked where relevant:
  - [ ] `CGO_ENABLED=1 go build ./cmd/sftpsyncbar` (macOS)
  - [ ] `CGO_ENABLED=1 go build ./cmd/sftpsynctray` (Linux, GTK/AppIndicator headers installed)
- [ ] Docs, guides, or assets updated for user-visible changes
- [ ] Relative links and asset paths checked (if docs/assets changed)

## Security

- [ ] No secrets, plaintext passwords, private keys, or real credentials added
- [ ] No plaintext password examples added to docs or config samples
- [ ] Config sensitive values use secret references (`password_file`, keychain, `${ENV_VAR}`, ssh-agent)

<details>
<summary>v0.2.0 release-note checklist</summary>

- [ ] User-visible changes have a concise release-note bullet
- [ ] Breaking config or CLI changes are called out explicitly
- [ ] Platform notes reflect current support (macOS, Linux; Windows skipped)

</details>

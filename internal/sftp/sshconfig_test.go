package sftp

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/r1chjames/sftp-sync/internal/config"
)

func TestResolveSSHConfigMissingFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	got, err := ResolveSSHConfig("photo")
	if err != nil {
		t.Fatalf("ResolveSSHConfig: %v", err)
	}
	if !reflect.DeepEqual(got, sshConfigValues{}) {
		t.Fatalf("ResolveSSHConfig = %+v, want zero sshConfigValues", got)
	}
}

func TestResolveSSHConfigParsesRealFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeSSHConfig(t, home, `
# A comment and a blank line follow.

Host photo
hOsTnAmE=first.example.com
HostName second.example.com
Port=2222
User photouser
IdentityFile ~/.ssh/id_photo
`)

	got, err := ResolveSSHConfig("photo")
	if err != nil {
		t.Fatalf("ResolveSSHConfig: %v", err)
	}
	want := sshConfigValues{
		HostName:      "first.example.com",
		Port:          2222,
		User:          "photouser",
		IdentityFiles: []string{filepath.Join(home, ".ssh", "id_photo")},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ResolveSSHConfig = %+v, want %+v", got, want)
	}
}

func TestResolveSSHConfigMatchesWildcardsAndNegation(t *testing.T) {
	blocks, err := parseSSHConfig(strings.NewReader(`
Host web?
	User web
Host *.example.com !db.example.com
	User example
Host db.example.com
	User database
Host alpha beta !gamma
	User multi
`))
	if err != nil {
		t.Fatalf("parseSSHConfig: %v", err)
	}

	tests := []struct {
		alias string
		want  string
	}{
		{alias: "web1", want: "web"},
		{alias: "web22"},
		{alias: "app.example.com", want: "example"},
		{alias: "db.example.com", want: "database"},
		{alias: "alpha", want: "multi"},
		{alias: "beta", want: "multi"},
		{alias: "gamma"},
	}
	for _, tt := range tests {
		t.Run(tt.alias, func(t *testing.T) {
			got := resolveSSHConfig(blocks, tt.alias)
			if got.User != tt.want {
				t.Fatalf("resolveSSHConfig(%q).User = %q, want %q", tt.alias, got.User, tt.want)
			}
		})
	}
}

func TestResolveSSHConfigFirstMatchWinsAcrossBlocks(t *testing.T) {
	blocks, err := parseSSHConfig(strings.NewReader(`
Host app.example.com
	User specific
Host *.example.com
	User wildcard
	Port 2200
`))
	if err != nil {
		t.Fatalf("parseSSHConfig: %v", err)
	}

	got := resolveSSHConfig(blocks, "app.example.com")
	if got.User != "specific" {
		t.Errorf("User = %q, want specific", got.User)
	}
	if got.Port != 2200 {
		t.Errorf("Port = %d, want 2200", got.Port)
	}
}

func TestResolveSSHConfigGlobalDirectivesAndUnknownDirectives(t *testing.T) {
	blocks, err := parseSSHConfig(strings.NewReader(`
User global
ProxyJump jump.example.com
Host photo
	HostName photo.example.com
	ProxyJump ignored.example.com
`))
	if err != nil {
		t.Fatalf("parseSSHConfig: %v", err)
	}

	got := resolveSSHConfig(blocks, "photo")
	want := sshConfigValues{HostName: "photo.example.com", User: "global"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resolveSSHConfig = %+v, want %+v", got, want)
	}
}

func TestResolveTargetUsesSSHConfigDefaults(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeSSHConfig(t, home, `
Host photos
	HostName photos.example.com
	Port 2222
	User cam
	IdentityFile ~/.ssh/id_photo
`)
	keyPath := filepath.Join(home, ".ssh", "id_photo")
	if err := os.WriteFile(keyPath, []byte("key"), 0o600); err != nil {
		t.Fatalf("write identity file: %v", err)
	}

	c := New(&config.Config{SFTP: config.SFTPConfig{
		Host: "photos", Port: 22, User: "", KeyPath: "",
	}})
	got, err := c.resolveTarget()
	if err != nil {
		t.Fatalf("resolveTarget: %v", err)
	}
	want := connectionTarget{
		Host: "photos.example.com", Port: 2222, User: "cam", KeyPath: keyPath,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resolveTarget = %+v, want %+v", got, want)
	}
}

func TestResolveTargetPrefersExplicitConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeSSHConfig(t, home, `
Host photos
	HostName photos.example.com
	Port 2222
	User cam
	IdentityFile ~/.ssh/id_photo
`)
	keyPath := filepath.Join(home, ".ssh", "id_photo")
	if err := os.WriteFile(keyPath, []byte("key"), 0o600); err != nil {
		t.Fatalf("write identity file: %v", err)
	}

	c := New(&config.Config{SFTP: config.SFTPConfig{
		Host: "photos", Port: 2200, User: "explicit", KeyPath: "/custom/key",
	}})
	got, err := c.resolveTarget()
	if err != nil {
		t.Fatalf("resolveTarget: %v", err)
	}
	want := connectionTarget{
		Host: "photos.example.com", Port: 2200, User: "explicit", KeyPath: "/custom/key",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resolveTarget = %+v, want %+v", got, want)
	}
}

func TestResolveTargetSkipsMissingIdentityFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeSSHConfig(t, home, `
Host photos
	HostName photos.example.com
	IdentityFile ~/.ssh/missing
`)

	c := New(&config.Config{SFTP: config.SFTPConfig{
		Host: "photos", Port: 0, User: "",
	}})
	got, err := c.resolveTarget()
	if err != nil {
		t.Fatalf("resolveTarget: %v", err)
	}
	want := connectionTarget{Host: "photos.example.com", Port: 0, User: "", KeyPath: ""}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resolveTarget = %+v, want %+v", got, want)
	}
}

func writeSSHConfig(t *testing.T, home, contents string) {
	t.Helper()
	dir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create .ssh directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte(contents), 0o600); err != nil {
		t.Fatalf("write SSH config: %v", err)
	}
}

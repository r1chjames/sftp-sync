package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r1chjames/sftp-sync/internal/apiclient"
	"github.com/r1chjames/sftp-sync/internal/config"
	"github.com/r1chjames/sftp-sync/internal/syncer"
)

func initInput(lines ...string) string {
	return strings.Join(lines, "\n") + "\n"
}

// runInitCLI runs the init command with a strings.Reader as stdin and a temp
// config directory, restoring the CLI env afterwards.
func runInitCLI(t *testing.T, input, configDir string, dry func(context.Context, *config.Config) syncer.DryRunResult, c jobClient) (int, string, string) {
	t.Helper()
	old := initEnvForCLI
	initEnvForCLI = func() initEnv {
		return initEnv{
			Stdin:     strings.NewReader(input),
			ConfigDir: configDir,
			DryRun:    dry,
		}
	}
	t.Cleanup(func() { initEnvForCLI = old })
	return runCLI(t, c, "init")
}

func okInitDryRun(calls *int, seen **config.Config) func(context.Context, *config.Config) syncer.DryRunResult {
	return func(_ context.Context, cfg *config.Config) syncer.DryRunResult {
		if calls != nil {
			*calls++
		}
		if seen != nil {
			*seen = cfg
		}
		return syncer.DryRunResult{
			Connected:     true,
			RemoteFiles:   5,
			EligibleFiles: 2,
			EligibleBytes: 2048,
			Warnings:      []string{"walk incomplete"},
		}
	}
}

func readInitConfig(t *testing.T, path string) (*config.Config, string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved config %s: %v", path, err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("config.Load(%s): %v\n%s", path, err, data)
	}
	return cfg, string(data)
}

func assertFileMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s mode = %04o, want %04o", path, got, want)
	}
}

func TestUsageListsInit(t *testing.T) {
	if !strings.Contains(usageText, "  init") {
		t.Fatalf("usageText missing init:\n%s", usageText)
	}
}

func TestSlugify(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{in: "Sony A7IV", want: "sony-a7iv"},
		{in: "  My Photos (2024)! ", want: "my-photos-2024"},
		{in: "a---b__c", want: "a-b-c"},
		{in: "!!!", want: ""},
		{in: "  ", want: ""},
		{in: "photos.example.com", want: "photos-example-com"},
		{in: "UPPER_case 123", want: "upper-case-123"},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			if got := slugify(tt.in); got != tt.want {
				t.Fatalf("slugify(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestInitAgentHappyPath(t *testing.T) {
	base := t.TempDir()
	configDir := filepath.Join(base, "jobs")
	local := filepath.Join(base, "photos")
	c := &fakeClient{}
	var calls int
	var seen *config.Config
	dry := okInitDryRun(&calls, &seen)

	input := initInput(
		"Sony A7IV",          // name
		"photos.example.com", // host
		"",                   // port default 22
		"alice",              // user
		"agent",              // auth
		"/photos",            // remote
		local,                // local destination
		"",                   // folder default year_month
		"",                   // preset default photos
		"",                   // collision default rename
		"",                   // interval default 60s
		"y",                  // add to daemon
	)
	code, stdout, stderr := runInitCLI(t, input, configDir, dry, c)
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, exitOK, stdout, stderr)
	}
	if calls != 1 {
		t.Fatalf("dry run calls = %d, want 1", calls)
	}
	if seen == nil {
		t.Fatal("dry run did not receive a config")
	}
	if seen.Name != "Sony A7IV" || seen.SFTP.Host != "photos.example.com" || seen.SFTP.Port != 22 ||
		seen.SFTP.User != "alice" || seen.SFTP.RemotePath != "/photos" {
		t.Fatalf("dry run config = %+v", seen)
	}
	if seen.Sync.FolderStructure != "year_month" || seen.Sync.CollisionPolicy != "rename" ||
		seen.Sync.Interval != 60*time.Second {
		t.Fatalf("sync defaults = %+v", seen.Sync)
	}
	if seen.SFTP.Password != "" || seen.SFTP.KeyPath != "" || seen.SFTP.PasswordFile != "" ||
		seen.SFTP.PasswordKeychain != "" {
		t.Fatalf("unexpected auth fields in config: %+v", seen.SFTP)
	}

	savedPath := filepath.Join(configDir, "sony-a7iv.yaml")
	cfg, raw := readInitConfig(t, savedPath)
	if cfg.Name != "Sony A7IV" || cfg.SFTP.Host != "photos.example.com" || cfg.SFTP.Port != 22 {
		t.Fatalf("saved config = %+v", cfg)
	}
	if len(cfg.Sync.Extensions) != 5 || cfg.Sync.Extensions[0] != ".jpg" || cfg.Sync.Extensions[4] != ".tiff" {
		t.Fatalf("extensions = %#v", cfg.Sync.Extensions)
	}
	if strings.Contains(raw, "password") {
		t.Fatalf("YAML should not contain password fields:\n%s", raw)
	}
	assertFileMode(t, savedPath, 0o600)
	assertFileMode(t, configDir, 0o700)

	if len(c.calls) != 1 || c.calls[0] != "add" || c.lastID != savedPath {
		t.Fatalf("client calls = %v, lastID = %q, want add %q", c.calls, c.lastID, savedPath)
	}
	for _, want := range []string{"connected: yes", "remote files: 5 (eligible: 2", "warning: walk incomplete", "config saved: " + savedPath, "added job abc12345"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout missing %q:\n%s", want, stdout)
		}
	}
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
}

func TestInitKeyAuthPassphraseFile(t *testing.T) {
	configDir := filepath.Join(t.TempDir(), "jobs")
	local := filepath.Join(t.TempDir(), "dest")
	var calls int
	c := &fakeClient{}
	input := initInput(
		"", // empty name falls back to host slug
		"photos.example.com",
		"2222",
		"bob",
		"key",
		"/home/bob/.ssh/id_ed25519",
		"/home/bob/.ssh/passphrase",
		"", // no passphrase keychain
		"/photos",
		local,
		"year",
		"photos",
		"skip",
		"5m",
		"n", // do not add to daemon
	)
	code, stdout, stderr := runInitCLI(t, input, configDir, okInitDryRun(&calls, nil), c)
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, exitOK, stdout, stderr)
	}
	if len(c.calls) != 0 {
		t.Fatalf("client calls = %v, want none", c.calls)
	}
	savedPath := filepath.Join(configDir, "photos-example-com.yaml")
	cfg, raw := readInitConfig(t, savedPath)
	if cfg.SFTP.KeyPath != "/home/bob/.ssh/id_ed25519" {
		t.Fatalf("key_path = %q", cfg.SFTP.KeyPath)
	}
	if cfg.SFTP.PassphraseFile != "/home/bob/.ssh/passphrase" || cfg.SFTP.PassphraseKeychain != "" {
		t.Fatalf("passphrase fields = %q / %q", cfg.SFTP.PassphraseFile, cfg.SFTP.PassphraseKeychain)
	}
	if cfg.SFTP.Password != "" || cfg.SFTP.PasswordFile != "" || cfg.SFTP.PasswordKeychain != "" {
		t.Fatalf("unexpected password fields: %+v", cfg.SFTP)
	}
	if cfg.Sync.FolderStructure != "year" || cfg.Sync.CollisionPolicy != "skip" || cfg.Sync.Interval != 5*time.Minute {
		t.Fatalf("sync = %+v", cfg.Sync)
	}
	if !strings.Contains(raw, "key_path: /home/bob/.ssh/id_ed25519") || !strings.Contains(raw, "passphrase_file: /home/bob/.ssh/passphrase") {
		t.Fatalf("YAML missing key auth fields:\n%s", raw)
	}
	if strings.Contains(raw, "passphrase_keychain") || strings.Contains(raw, "password") {
		t.Fatalf("YAML has unexpected secret fields:\n%s", raw)
	}
	if !strings.Contains(stdout, "add the job later with: sftpsync add "+savedPath) {
		t.Fatalf("stdout missing add-later hint:\n%s", stdout)
	}
}

func TestInitKeychainAuth(t *testing.T) {
	base := t.TempDir()
	configDir := filepath.Join(base, "jobs")
	local := filepath.Join(base, "dest")
	c := &fakeClient{}
	input := initInput(
		"Keychain Job",
		"host.example.com",
		"",
		"carol",
		"keychain",
		"", // accept default sftpsync/<slug>
		"/photos",
		local,
		"none",
		"photos",
		"error",
		"30s",
		"n",
	)
	code, stdout, stderr := runInitCLI(t, input, configDir, okInitDryRun(nil, nil), c)
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, exitOK, stdout, stderr)
	}
	cfg, raw := readInitConfig(t, filepath.Join(configDir, "keychain-job.yaml"))
	if cfg.SFTP.PasswordKeychain != "sftpsync/keychain-job" {
		t.Fatalf("password_keychain = %q", cfg.SFTP.PasswordKeychain)
	}
	if cfg.SFTP.Password != "" || cfg.SFTP.PasswordFile != "" || cfg.SFTP.KeyPath != "" {
		t.Fatalf("unexpected auth fields: %+v", cfg.SFTP)
	}
	if !strings.Contains(raw, "password_keychain: sftpsync/keychain-job") {
		t.Fatalf("YAML missing password_keychain:\n%s", raw)
	}
	if strings.Contains(raw, "password:") {
		t.Fatalf("YAML must not include plaintext password:\n%s", raw)
	}
}

func TestInitPasswordFileAuth(t *testing.T) {
	base := t.TempDir()
	configDir := filepath.Join(base, "jobs")
	local := filepath.Join(base, "dest")
	input := initInput(
		"Password Job",
		"host.example.com",
		"",
		"dave",
		"password_file",
		"/etc/sftpsync/password",
		"/photos",
		local,
		"",
		"",
		"",
		"",
		"n",
	)
	code, stdout, stderr := runInitCLI(t, input, configDir, okInitDryRun(nil, nil), &fakeClient{})
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, exitOK, stdout, stderr)
	}
	cfg, raw := readInitConfig(t, filepath.Join(configDir, "password-job.yaml"))
	if cfg.SFTP.PasswordFile != "/etc/sftpsync/password" {
		t.Fatalf("password_file = %q", cfg.SFTP.PasswordFile)
	}
	if cfg.SFTP.Password != "" || cfg.SFTP.PasswordKeychain != "" || cfg.SFTP.KeyPath != "" {
		t.Fatalf("unexpected auth fields: %+v", cfg.SFTP)
	}
	if !strings.Contains(raw, "password_file: /etc/sftpsync/password") {
		t.Fatalf("YAML missing password_file:\n%s", raw)
	}
	if strings.Contains(raw, "password:") {
		t.Fatalf("YAML must not include plaintext password:\n%s", raw)
	}
}

func TestInitExtensionPresets(t *testing.T) {
	tests := []struct {
		name       string
		preset     string
		customExts []string
		want       []string
	}{
		{
			name:   "raw+jpeg",
			preset: "raw+jpeg",
			want:   []string{".jpg", ".jpeg", ".heic", ".raw", ".cr2", ".cr3", ".arw", ".nef", ".dng", ".mov"},
		},
		{
			name:   "all",
			preset: "all",
			want:   []string{},
		},
		{
			name:       "custom normalizes and dedupes",
			preset:     "custom",
			customExts: []string{"", "JPG, .cr2, png, jpg"},
			want:       []string{".jpg", ".cr2", ".png"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			configDir := filepath.Join(base, "jobs")
			local := filepath.Join(base, "dest")
			lines := []string{
				"Ext Job",
				"host.example.com",
				"",
				"erin",
				"agent",
				"/photos",
				local,
				"year_month",
				tt.preset,
			}
			lines = append(lines, tt.customExts...)
			lines = append(lines,
				"rename",
				"60s",
				"n",
			)
			code, stdout, stderr := runInitCLI(t, initInput(lines...), configDir, okInitDryRun(nil, nil), &fakeClient{})
			if code != exitOK {
				t.Fatalf("exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, exitOK, stdout, stderr)
			}
			cfg, raw := readInitConfig(t, filepath.Join(configDir, "ext-job.yaml"))
			if len(cfg.Sync.Extensions) != len(tt.want) {
				t.Fatalf("extensions = %#v, want %#v (YAML:\n%s)", cfg.Sync.Extensions, tt.want, raw)
			}
			for i, want := range tt.want {
				if cfg.Sync.Extensions[i] != want {
					t.Fatalf("extensions = %#v, want %#v", cfg.Sync.Extensions, tt.want)
				}
			}
		})
	}
}

func TestInitFailedDryRun(t *testing.T) {
	failDry := func(context.Context, *config.Config) syncer.DryRunResult {
		return syncer.DryRunResult{
			Error:    "connect: connection refused",
			Warnings: []string{"check host"},
		}
	}
	fields := []string{
		"Fail Job",
		"host.example.com",
		"",
		"frank",
		"agent",
		"/photos",
		"/tmp/dest",
		"",
		"",
		"",
		"",
	}

	t.Run("decline does not save", func(t *testing.T) {
		base := t.TempDir()
		configDir := filepath.Join(base, "jobs")
		input := initInput(append(fields, "n")...)
		code, stdout, stderr := runInitCLI(t, input, configDir, failDry, &fakeClient{})
		if code != exitFailure {
			t.Fatalf("exit code = %d, want %d", code, exitFailure)
		}
		if _, err := os.Stat(configDir); !os.IsNotExist(err) {
			t.Fatalf("config dir should not have been created (err %v)", err)
		}
		for _, want := range []string{"test failed: connect: connection refused", "warning: check host"} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("stdout missing %q:\n%s", want, stdout)
			}
		}
		if !strings.Contains(stderr, "no config saved") {
			t.Fatalf("stderr = %q", stderr)
		}
	})

	t.Run("accept saves anyway", func(t *testing.T) {
		base := t.TempDir()
		configDir := filepath.Join(base, "jobs")
		c := &fakeClient{}
		input := initInput(append(fields, "y", "n")...)
		code, stdout, stderr := runInitCLI(t, input, configDir, failDry, c)
		if code != exitOK {
			t.Fatalf("exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, exitOK, stdout, stderr)
		}
		cfg, _ := readInitConfig(t, filepath.Join(configDir, "fail-job.yaml"))
		if cfg.SFTP.Host != "host.example.com" {
			t.Fatalf("saved config host = %q", cfg.SFTP.Host)
		}
		if len(c.calls) != 0 {
			t.Fatalf("client calls = %v, want none", c.calls)
		}
	})
}

func TestInitOverwritePrompt(t *testing.T) {
	fields := []string{
		"myjob",
		"host.example.com",
		"",
		"grace",
		"agent",
		"/photos",
		"/tmp/dest",
		"",
		"",
		"",
		"",
	}

	t.Run("decline leaves existing file unchanged", func(t *testing.T) {
		configDir := filepath.Join(t.TempDir(), "jobs")
		if err := os.MkdirAll(configDir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(configDir, "myjob.yaml")
		original := "name: original\n"
		if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
			t.Fatal(err)
		}
		var calls int
		code, _, stderr := runInitCLI(t, initInput(append(fields, "n")...), configDir, okInitDryRun(&calls, nil), &fakeClient{})
		if code != exitFailure {
			t.Fatalf("exit code = %d, want %d", code, exitFailure)
		}
		if calls != 0 {
			t.Fatalf("dry run calls = %d, want 0", calls)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != original {
			t.Fatalf("existing config changed:\n%s", data)
		}
		if !strings.Contains(stderr, "left unchanged") {
			t.Fatalf("stderr = %q", stderr)
		}
	})

	t.Run("accept overwrites", func(t *testing.T) {
		configDir := filepath.Join(t.TempDir(), "jobs")
		if err := os.MkdirAll(configDir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(configDir, "myjob.yaml")
		if err := os.WriteFile(path, []byte("name: original\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr := runInitCLI(t, initInput(append(fields, "y", "n")...), configDir, okInitDryRun(nil, nil), &fakeClient{})
		if code != exitOK {
			t.Fatalf("exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, exitOK, stdout, stderr)
		}
		cfg, _ := readInitConfig(t, path)
		if cfg.Name != "myjob" {
			t.Fatalf("overwritten config name = %q", cfg.Name)
		}
	})
}

func TestInitDaemonUnreachable(t *testing.T) {
	base := t.TempDir()
	configDir := filepath.Join(base, "jobs")
	local := filepath.Join(base, "dest")
	c := &fakeClient{err: &apiclient.UnreachableError{Err: errors.New("dial unix /tmp/daemon.sock: connect: no such file")}}
	input := initInput(
		"Offline Job",
		"host.example.com",
		"",
		"heidi",
		"agent",
		"/photos",
		local,
		"",
		"",
		"",
		"",
		"y",
	)
	code, stdout, stderr := runInitCLI(t, input, configDir, okInitDryRun(nil, nil), c)
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, exitOK, stdout, stderr)
	}
	savedPath := filepath.Join(configDir, "offline-job.yaml")
	if _, err := os.Stat(savedPath); err != nil {
		t.Fatalf("saved config missing after unreachable daemon: %v", err)
	}
	if len(c.calls) != 1 || c.lastID != savedPath {
		t.Fatalf("client calls = %v, lastID = %q", c.calls, c.lastID)
	}
	if !strings.Contains(stdout, "daemon is not reachable") || !strings.Contains(stdout, "sftpsync add "+savedPath) {
		t.Fatalf("stdout missing unreachable guidance:\n%s", stdout)
	}
}

func TestInitRePromptsOnInvalidInput(t *testing.T) {
	base := t.TempDir()
	configDir := filepath.Join(base, "jobs")
	local := filepath.Join(base, "dest")
	input := initInput(
		"Invalid Job",
		"",                 // host required
		"real.example.com", // host
		"0",                // bad port
		"70000",            // bad port
		"notaport",         // bad port
		"2222",             // good port
		"",                 // user required
		"carol",            // good user
		"bogus",            // bad auth
		"password_file",    // good auth
		"",                 // password file required
		"/tmp/password",    // good password file
		"",                 // remote path required
		"/photos",          // good remote
		local,              // local destination
		"daily",            // bad folder structure
		"year",             // good folder structure
		"gif",              // bad preset
		"all",              // good preset
		"overwrite",        // bad collision
		"skip",             // good collision
		"soon",             // bad interval
		"0s",               // bad interval
		"-5s",              // bad interval
		"15s",              // good interval
		"maybe",            // bad add confirmation
		"n",                // good add confirmation
	)
	code, stdout, stderr := runInitCLI(t, input, configDir, okInitDryRun(nil, nil), &fakeClient{})
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, exitOK, stdout, stderr)
	}
	cfg, _ := readInitConfig(t, filepath.Join(configDir, "invalid-job.yaml"))
	if cfg.SFTP.Host != "real.example.com" || cfg.SFTP.Port != 2222 || cfg.SFTP.User != "carol" {
		t.Fatalf("sftp = %+v", cfg.SFTP)
	}
	if cfg.SFTP.PasswordFile != "/tmp/password" || cfg.SFTP.Password != "" {
		t.Fatalf("auth = %+v", cfg.SFTP)
	}
	if cfg.Sync.FolderStructure != "year" || cfg.Sync.CollisionPolicy != "skip" || cfg.Sync.Interval != 15*time.Second {
		t.Fatalf("sync = %+v", cfg.Sync)
	}
	if len(cfg.Sync.Extensions) != 0 {
		t.Fatalf("extensions = %#v, want empty", cfg.Sync.Extensions)
	}
	for _, want := range []string{"sftp.host is required", "port must be", "choose one of", "interval must be", "please answer y or n"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout missing %q:\n%s", want, stdout)
		}
	}
}

func TestInitEOFExitsCleanlyWithoutWriting(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{name: "empty input", input: ""},
		{name: "mid wizard", input: initInput("Partial Job", "host.example.com")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := t.TempDir()
			configDir := filepath.Join(base, "jobs")
			var calls int
			code, _, stderr := runInitCLI(t, tt.input, configDir, okInitDryRun(&calls, nil), &fakeClient{})
			if code != exitFailure {
				t.Fatalf("exit code = %d, want %d", code, exitFailure)
			}
			if calls != 0 {
				t.Fatalf("dry run calls = %d, want 0", calls)
			}
			if _, err := os.Stat(configDir); !os.IsNotExist(err) {
				t.Fatalf("config dir should not exist after EOF (err %v)", err)
			}
			if !strings.Contains(stderr, "unexpected end of input") {
				t.Fatalf("stderr = %q", stderr)
			}
		})
	}
}

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func baseConfig() *Config {
	return &Config{
		SFTP: SFTPConfig{
			Host:       "example.com",
			Port:       22,
			User:       "test",
			RemotePath: "/photos",
		},
		LocalPath: "/tmp/sync",
		Sync: SyncConfig{
			Interval: 60 * time.Second,
			Workers:  4,
		},
	}
}

func TestValidate_Interval(t *testing.T) {
	tests := []struct {
		name    string
		value   time.Duration
		wantErr bool
	}{
		{name: "positive interval is accepted", value: time.Minute},
		{name: "zero interval is rejected", value: 0, wantErr: true},
		{name: "negative interval is rejected", value: -time.Second, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseConfig()
			cfg.Sync.Interval = tt.value
			err := cfg.validate()
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
				if !strings.Contains(err.Error(), "sync.interval") {
					t.Fatalf("error = %v, want sync.interval", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestLoadDefaultsInterval(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	contents := "sftp:\n  host: example.com\n  user: test\n  remote_path: /photos\nlocal_path: /tmp/sync\n"
	if err := os.WriteFile(path, []byte(contents), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Sync.Interval != 60*time.Second {
		t.Fatalf("interval = %v, want 60s", cfg.Sync.Interval)
	}
}

func TestLoadName(t *testing.T) {
	tests := []struct {
		name     string
		line     string
		wantName string
	}{
		{name: "absent"},
		{name: "set", line: "name: Sony A7IV\n", wantName: "Sony A7IV"},
		{name: "trimmed", line: "name: \"  Sony A7IV  \"\n", wantName: "Sony A7IV"},
		{name: "whitespace only", line: "name: \"   \"\n", wantName: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			contents := tt.line + "sftp:\n  host: example.com\n  user: test\n  remote_path: /photos\nlocal_path: /tmp/sync\n"
			if err := os.WriteFile(path, []byte(contents), 0644); err != nil {
				t.Fatal(err)
			}

			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.Name != tt.wantName {
				t.Fatalf("name = %q, want %q", cfg.Name, tt.wantName)
			}
		})
	}
}

func TestValidate_FolderStructure(t *testing.T) {
	tests := []struct {
		name          string
		folder        string
		wantDefault   string
		wantErrSubstr string
	}{
		{name: "none", folder: "none", wantDefault: "none"},
		{name: "year", folder: "year", wantDefault: "year"},
		{name: "year_month", folder: "year_month", wantDefault: "year_month"},
		{name: "year_month_day", folder: "year_month_day", wantDefault: "year_month_day"},
		{name: "empty defaults to none", folder: "", wantDefault: "none"},
		{name: "invalid value", folder: "daily", wantErrSubstr: "must be one of"},
		{name: "case sensitive", folder: "YEAR", wantErrSubstr: "must be one of"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseConfig()
			cfg.Sync.FolderStructure = tt.folder
			err := cfg.validate()

			if tt.wantErrSubstr != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tt.wantErrSubstr)
				}
				if !strings.Contains(err.Error(), tt.wantErrSubstr) {
					t.Fatalf("expected error containing %q, got %v", tt.wantErrSubstr, err)
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cfg.Sync.FolderStructure != tt.wantDefault {
				t.Fatalf("FolderStructure = %q, want %q", cfg.Sync.FolderStructure, tt.wantDefault)
			}
		})
	}
}

func TestCollisionPolicyDefaultAndValidation(t *testing.T) {
	tests := []struct {
		name    string
		policy  string
		want    string
		wantErr bool
	}{
		{name: "unspecified defaults to rename", policy: "", want: CollisionRename},
		{name: "error", policy: "error", want: CollisionError},
		{name: "skip", policy: "skip", want: CollisionSkip},
		{name: "rename", policy: "rename", want: CollisionRename},
		{name: "unknown is rejected", policy: "overwrite", wantErr: true},
		{name: "case matters", policy: "Rename", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseConfig()
			cfg.Sync.CollisionPolicy = tt.policy

			err := cfg.validate()

			if tt.wantErr {
				if err == nil {
					t.Fatalf("validate() = nil, want an error for %q", tt.policy)
				}
				return
			}
			if err != nil {
				t.Fatalf("validate() error = %v", err)
			}
			if cfg.Sync.CollisionPolicy != tt.want {
				t.Fatalf("policy = %q, want %q", cfg.Sync.CollisionPolicy, tt.want)
			}
		})
	}
}

func TestMaxAttemptsDefaultAndValidation(t *testing.T) {
	tests := []struct {
		name    string
		value   int
		want    int
		wantErr bool
	}{
		{name: "unset defaults to three", value: 0, want: 3},
		{name: "one is allowed", value: 1, want: 1},
		{name: "ten is allowed", value: 10, want: 10},
		{name: "negative is rejected", value: -1, wantErr: true},
		{name: "above the ceiling is rejected", value: 11, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseConfig()
			cfg.Sync.MaxAttempts = tt.value

			err := cfg.validate()

			if tt.wantErr {
				if err == nil {
					t.Fatalf("validate() = nil, want an error for %d", tt.value)
				}
				if !strings.Contains(err.Error(), "sync.max_attempts") {
					t.Fatalf("error = %v, want sync.max_attempts", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("validate() error = %v", err)
			}
			if cfg.Sync.MaxAttempts != tt.want {
				t.Fatalf("max attempts = %d, want %d", cfg.Sync.MaxAttempts, tt.want)
			}
		})
	}
}

func TestVerifyDefaultAndValidation(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		want    string
		wantErr bool
	}{
		{name: "unset defaults to size", value: "", want: VerifySize},
		{name: "size", value: "size", want: VerifySize},
		{name: "sha256", value: "sha256", want: VerifySHA256},
		{name: "unknown is rejected", value: "md5", wantErr: true},
		{name: "case matters", value: "SHA256", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseConfig()
			cfg.Sync.Verify = tt.value

			err := cfg.validate()

			if tt.wantErr {
				if err == nil {
					t.Fatalf("validate() = nil, want an error for %q", tt.value)
				}
				if !strings.Contains(err.Error(), "sync.verify") {
					t.Fatalf("error = %v, want sync.verify", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("validate() error = %v", err)
			}
			if cfg.Sync.Verify != tt.want {
				t.Fatalf("verify = %q, want %q", cfg.Sync.Verify, tt.want)
			}
		})
	}
}

func TestLoadGroupSidecars(t *testing.T) {
	tests := []struct {
		name string
		sync string
		want bool
	}{
		{name: "omitted defaults to true", sync: "sync:\n  interval: 60s\n", want: true},
		{name: "explicit true", sync: "sync:\n  interval: 60s\n  group_sidecars: true\n", want: true},
		{name: "explicit false", sync: "sync:\n  interval: 60s\n  group_sidecars: false\n", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			contents := "sftp:\n  host: example.com\n  user: test\n  remote_path: /photos\nlocal_path: /tmp/sync\n" + tt.sync
			if err := os.WriteFile(path, []byte(contents), 0644); err != nil {
				t.Fatal(err)
			}

			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.Sync.GroupSidecars == nil {
				t.Fatal("GroupSidecars = nil, want non-nil")
			}
			if *cfg.Sync.GroupSidecars != tt.want {
				t.Fatalf("GroupSidecars = %v, want %v", *cfg.Sync.GroupSidecars, tt.want)
			}
			if cfg.Sync.ShouldGroupSidecars() != tt.want {
				t.Fatalf("ShouldGroupSidecars() = %v, want %v", cfg.Sync.ShouldGroupSidecars(), tt.want)
			}
		})
	}

	if !(SyncConfig{}).ShouldGroupSidecars() {
		t.Fatal("zero-value ShouldGroupSidecars() = false, want true")
	}
}

func secretTestConfig(fields ...string) string {
	var contents strings.Builder
	contents.WriteString("sftp:\n  host: example.com\n  user: test\n  remote_path: /photos\n")
	for _, field := range fields {
		contents.WriteString("  ")
		contents.WriteString(field)
		contents.WriteByte('\n')
	}
	contents.WriteString("local_path: /tmp/sync\n")
	return contents.String()
}

func writeSecretTestConfig(t *testing.T, contents string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(contents), mode); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("chmod config: %v", err)
	}
	return path
}

func unsetSecretTestEnv(t *testing.T, name string) {
	t.Helper()
	t.Setenv(name, "placeholder")
	if err := os.Unsetenv(name); err != nil {
		t.Fatalf("unset %s: %v", name, err)
	}
}

func TestLoadExpandsPasswordEnvironmentWithoutTrimmingSpaces(t *testing.T) {
	const envName = "SFTP_SYNC_CONFIG_TEST_PASSWORD_VALUE"
	const want = "  p@ss word with spaces  "
	t.Setenv(envName, want)

	path := writeSecretTestConfig(t, secretTestConfig(`password: "${`+envName+`}"`), 0600)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.SFTP.Password != want {
		t.Fatalf("password = %q, want %q", cfg.SFTP.Password, want)
	}
}

func TestLoadExpandsSecretFilePathsAndLoadsKeychainFields(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	t.Run("file paths expand home and environment", func(t *testing.T) {
		const passwordEnv = "SFTP_SYNC_CONFIG_TEST_PASSWORD_FILE_VALUE"
		const passphraseEnv = "SFTP_SYNC_CONFIG_TEST_PASSPHRASE_FILE_VALUE"
		t.Setenv(passwordEnv, "current")
		t.Setenv(passphraseEnv, "current")

		path := writeSecretTestConfig(t, secretTestConfig(
			`password_file: "~/passwords/${`+passwordEnv+`}"`,
			`passphrase_file: "~/passphrases/${`+passphraseEnv+`}"`,
		), 0600)
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if want := filepath.Join(home, "passwords/current"); cfg.SFTP.PasswordFile != want {
			t.Fatalf("password_file = %q, want %q", cfg.SFTP.PasswordFile, want)
		}
		if want := filepath.Join(home, "passphrases/current"); cfg.SFTP.PassphraseFile != want {
			t.Fatalf("passphrase_file = %q, want %q", cfg.SFTP.PassphraseFile, want)
		}
	})

	t.Run("keychain references load without conflicts", func(t *testing.T) {
		path := writeSecretTestConfig(t, secretTestConfig(
			"password_keychain: service/password-account",
			"passphrase_keychain: service/passphrase-account",
		), 0600)
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.SFTP.PasswordKeychain != "service/password-account" {
			t.Fatalf("password_keychain = %q", cfg.SFTP.PasswordKeychain)
		}
		if cfg.SFTP.PassphraseKeychain != "service/passphrase-account" {
			t.Fatalf("passphrase_keychain = %q", cfg.SFTP.PassphraseKeychain)
		}
	})
}

func TestLoadMissingSecretEnvironmentVariable(t *testing.T) {
	const canary = "secret-looking-canary-do-not-leak"
	tests := []struct {
		name    string
		field   string
		missing string
		extra   string
	}{
		{
			name:    "password",
			field:   "password",
			missing: "SFTP_SYNC_CONFIG_TEST_MISSING_PASSWORD",
			extra:   `password_file: "/tmp/` + canary + `"`,
		},
		{
			name:    "password file",
			field:   "password_file",
			missing: "SFTP_SYNC_CONFIG_TEST_MISSING_PASSWORD_FILE",
			extra:   `password: "` + canary + `"`,
		},
		{
			name:    "passphrase file",
			field:   "passphrase_file",
			missing: "SFTP_SYNC_CONFIG_TEST_MISSING_PASSPHRASE_FILE",
			extra:   `password: "` + canary + `"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			unsetSecretTestEnv(t, tt.missing)
			path := writeSecretTestConfig(t, secretTestConfig(
				tt.field+`: "${`+tt.missing+`}"`,
				tt.extra,
			), 0600)

			_, err := Load(path)
			if err == nil {
				t.Fatal("Load succeeded with an unset environment variable")
			}
			if !strings.Contains(err.Error(), tt.missing) {
				t.Fatalf("error = %q, want variable name %q", err, tt.missing)
			}
			if strings.Contains(err.Error(), canary) {
				t.Fatalf("error contains secret-looking value: %q", err)
			}
		})
	}
}

func TestValidateRejectsConflictingSecretSources(t *testing.T) {
	tests := []struct {
		name      string
		configure func(*Config)
	}{
		{
			name: "password and password file",
			configure: func(cfg *Config) {
				cfg.SFTP.Password = "secret"
				cfg.SFTP.PasswordFile = "/tmp/password"
			},
		},
		{
			name: "password and password keychain",
			configure: func(cfg *Config) {
				cfg.SFTP.Password = "secret"
				cfg.SFTP.PasswordKeychain = "service/account"
			},
		},
		{
			name: "password file and password keychain",
			configure: func(cfg *Config) {
				cfg.SFTP.PasswordFile = "/tmp/password"
				cfg.SFTP.PasswordKeychain = "service/account"
			},
		},
		{
			name: "passphrase file and passphrase keychain",
			configure: func(cfg *Config) {
				cfg.SFTP.PassphraseFile = "/tmp/passphrase"
				cfg.SFTP.PassphraseKeychain = "service/account"
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseConfig()
			tt.configure(cfg)
			err := cfg.validate()
			if err == nil {
				t.Fatal("validate succeeded with conflicting secret sources")
			}
			if !strings.Contains(err.Error(), "set only one") {
				t.Fatalf("error = %q, want %q", err, "set only one")
			}
		})
	}
}

func TestLoadSecretWarnings(t *testing.T) {
	t.Run("literal password and permissive config warn without leaking", func(t *testing.T) {
		const password = "literal-secret-canary"
		path := writeSecretTestConfig(t, secretTestConfig(`password: "`+password+`"`), 0644)
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}

		warnings := strings.Join(cfg.Warnings(), "\n")
		for _, want := range []string{"plaintext", "sftp.password", "permissions"} {
			if !strings.Contains(warnings, want) {
				t.Errorf("warnings = %q, want mention of %q", warnings, want)
			}
		}
		if strings.Contains(warnings, password) {
			t.Fatalf("warnings contain password value: %q", warnings)
		}
	})

	t.Run("environment password and private config do not warn", func(t *testing.T) {
		const envName = "SFTP_SYNC_CONFIG_TEST_WARNING_PASSWORD"
		t.Setenv(envName, "expanded-secret-canary")
		path := writeSecretTestConfig(t, secretTestConfig(`password: "${`+envName+`}"`), 0600)
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if warnings := cfg.Warnings(); len(warnings) != 0 {
			t.Fatalf("warnings = %v, want none", warnings)
		}
	})
}

func TestCheckFilePermissionsForSecretConfigs(t *testing.T) {
	tests := []struct {
		name         string
		mode         os.FileMode
		wantWarnings bool
	}{
		{name: "0644", mode: 0644, wantWarnings: true},
		{name: "0600", mode: 0600, wantWarnings: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte("config"), tt.mode); err != nil {
				t.Fatalf("write file: %v", err)
			}
			if err := os.Chmod(path, tt.mode); err != nil {
				t.Fatalf("chmod file: %v", err)
			}
			warnings := CheckFilePermissions(path)
			if tt.wantWarnings && len(warnings) == 0 {
				t.Fatal("CheckFilePermissions returned no warnings for 0644")
			}
			if !tt.wantWarnings && len(warnings) != 0 {
				t.Fatalf("CheckFilePermissions returned %v for 0600", warnings)
			}
		})
	}
}

func TestValidate_MaxBytesPerSec(t *testing.T) {
	tests := []struct {
		name    string
		value   int64
		wantErr bool
	}{
		{name: "zero is unlimited", value: 0},
		{name: "positive is accepted", value: 1024 * 1024},
		{name: "negative is rejected", value: -1, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseConfig()
			cfg.Sync.MaxBytesPerSec = tt.value
			err := cfg.validate()
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}
				if !strings.Contains(err.Error(), "sync.max_bytes_per_sec") {
					t.Fatalf("error = %v, want sync.max_bytes_per_sec", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestValidate_QuietHours(t *testing.T) {
	tests := []struct {
		name             string
		quiet            *QuietHoursConfig
		wantTimezone     string
		wantErrSubstring string
	}{
		{
			name:         "same day window",
			quiet:        &QuietHoursConfig{Start: "09:00", End: "17:00", Timezone: "America/New_York"},
			wantTimezone: "America/New_York",
		},
		{
			name:         "overnight window",
			quiet:        &QuietHoursConfig{Start: "22:00", End: "07:00", Timezone: "Europe/London"},
			wantTimezone: "Europe/London",
		},
		{
			name:         "empty timezone defaults to UTC",
			quiet:        &QuietHoursConfig{Start: "00:00", End: "23:59"},
			wantTimezone: "UTC",
		},
		{
			name:             "invalid start format",
			quiet:            &QuietHoursConfig{Start: "9:00", End: "17:00"},
			wantErrSubstring: "sync.quiet_hours.start",
		},
		{
			name:             "start hour out of range",
			quiet:            &QuietHoursConfig{Start: "24:00", End: "17:00"},
			wantErrSubstring: "sync.quiet_hours.start",
		},
		{
			name:             "start minute out of range",
			quiet:            &QuietHoursConfig{Start: "09:60", End: "17:00"},
			wantErrSubstring: "sync.quiet_hours.start",
		},
		{
			name:             "invalid end format",
			quiet:            &QuietHoursConfig{Start: "09:00", End: "1700"},
			wantErrSubstring: "sync.quiet_hours.end",
		},
		{
			name:             "equal start and end is ambiguous",
			quiet:            &QuietHoursConfig{Start: "12:00", End: "12:00"},
			wantErrSubstring: "must differ",
		},
		{
			name:             "invalid timezone",
			quiet:            &QuietHoursConfig{Start: "09:00", End: "17:00", Timezone: "Mars/Olympus"},
			wantErrSubstring: "sync.quiet_hours.timezone",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseConfig()
			cfg.Sync.QuietHours = tt.quiet
			err := cfg.validate()

			if tt.wantErrSubstring != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tt.wantErrSubstring)
				}
				if !strings.Contains(err.Error(), tt.wantErrSubstring) {
					t.Fatalf("expected error containing %q, got %v", tt.wantErrSubstring, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cfg.Sync.QuietHours.Timezone != tt.wantTimezone {
				t.Fatalf("timezone = %q, want %q", cfg.Sync.QuietHours.Timezone, tt.wantTimezone)
			}
		})
	}
}

func TestLoadBandwidthAndQuietHours(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	contents := `sftp:
  host: example.com
  user: test
  remote_path: /photos
local_path: /tmp/sync
sync:
  interval: 60s
  max_bytes_per_sec: 524288
  quiet_hours:
    start: "22:00"
    end: "07:00"
    timezone: "Europe/London"
`
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Sync.MaxBytesPerSec != 524288 {
		t.Fatalf("max_bytes_per_sec = %d, want 524288", cfg.Sync.MaxBytesPerSec)
	}
	if cfg.Sync.QuietHours == nil {
		t.Fatal("quiet_hours = nil, want parsed window")
	}
	if cfg.Sync.QuietHours.Start != "22:00" || cfg.Sync.QuietHours.End != "07:00" || cfg.Sync.QuietHours.Timezone != "Europe/London" {
		t.Fatalf("quiet_hours = %+v, want 22:00-07:00 Europe/London", cfg.Sync.QuietHours)
	}
}

func TestLoadIncludeExclude(t *testing.T) {
	contents := `sftp:
  host: example.com
  user: test
  remote_path: /photos
local_path: /tmp/sync
sync:
  include:
    - "2025/**"
  exclude:
    - "@eaDir/**"
    - "**/thumbnails/**"
`
	path := writeSecretTestConfig(t, contents, 0600)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	wantInclude := []string{"2025/**"}
	if len(cfg.Sync.Include) != len(wantInclude) {
		t.Fatalf("include = %v, want %v", cfg.Sync.Include, wantInclude)
	}
	for i, want := range wantInclude {
		if cfg.Sync.Include[i] != want {
			t.Fatalf("include[%d] = %q, want %q", i, cfg.Sync.Include[i], want)
		}
	}
	wantExclude := []string{"@eaDir/**", "**/thumbnails/**"}
	if len(cfg.Sync.Exclude) != len(wantExclude) {
		t.Fatalf("exclude = %v, want %v", cfg.Sync.Exclude, wantExclude)
	}
	for i, want := range wantExclude {
		if cfg.Sync.Exclude[i] != want {
			t.Fatalf("exclude[%d] = %q, want %q", i, cfg.Sync.Exclude[i], want)
		}
	}
}

func TestMatchesMTimeUnbounded(t *testing.T) {
	cfg := baseConfig()
	for _, mtime := range []time.Time{
		time.Time{},
		time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2030, time.December, 31, 23, 59, 59, 999999999, time.UTC),
	} {
		if !cfg.MatchesMTime(mtime) {
			t.Errorf("MatchesMTime(%v) = false, want true with no bounds", mtime)
		}
	}
}

func TestMatchesMTimeDateBounds(t *testing.T) {
	tests := []struct {
		name  string
		since string
		until string
		mtime time.Time
		want  bool
	}{
		{
			name:  "start day includes midnight",
			since: " 2025-01-01 ",
			mtime: time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC),
			want:  true,
		},
		{
			name:  "before start day is rejected",
			since: "2025-01-01",
			mtime: time.Date(2024, time.December, 31, 23, 59, 59, 999999999, time.UTC),
			want:  false,
		},
		{
			name:  "end day includes final nanosecond",
			until: " 2025-01-02 ",
			mtime: time.Date(2025, time.January, 2, 23, 59, 59, 999999999, time.UTC),
			want:  true,
		},
		{
			name:  "next day midnight is rejected",
			until: "2025-01-02",
			mtime: time.Date(2025, time.January, 3, 0, 0, 0, 0, time.UTC),
			want:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseConfig()
			cfg.Sync.Since = tt.since
			cfg.Sync.Until = tt.until
			if got := cfg.MatchesMTime(tt.mtime); got != tt.want {
				t.Fatalf("MatchesMTime(%v) = %v, want %v", tt.mtime, got, tt.want)
			}
		})
	}
}

func TestMatchesMTimeRFC3339Bounds(t *testing.T) {
	cfg := baseConfig()
	cfg.Sync.Since = "2025-01-01T12:00:00Z"
	cfg.Sync.Until = "2025-01-02T12:00:00Z"

	tests := []struct {
		name  string
		mtime time.Time
		want  bool
	}{
		{name: "before since", mtime: time.Date(2025, time.January, 1, 11, 59, 59, 0, time.UTC), want: false},
		{name: "since is inclusive", mtime: time.Date(2025, time.January, 1, 12, 0, 0, 0, time.UTC), want: true},
		{name: "same instant with offset is inclusive", mtime: time.Date(2025, time.January, 1, 13, 0, 0, 0, time.FixedZone("", 3600)), want: true},
		{name: "between bounds", mtime: time.Date(2025, time.January, 1, 13, 0, 0, 0, time.UTC), want: true},
		{name: "until is inclusive", mtime: time.Date(2025, time.January, 2, 12, 0, 0, 0, time.UTC), want: true},
		{name: "after until", mtime: time.Date(2025, time.January, 2, 12, 0, 0, 1, time.UTC), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cfg.MatchesMTime(tt.mtime); got != tt.want {
				t.Fatalf("MatchesMTime(%v) = %v, want %v", tt.mtime, got, tt.want)
			}
		})
	}
}

func TestValidateDateBounds(t *testing.T) {
	tests := []struct {
		name           string
		since          string
		until          string
		wantSubstrings []string
	}{
		{name: "malformed since", since: "not-a-date", wantSubstrings: []string{"sync.since"}},
		{name: "malformed until", until: "not-a-date", wantSubstrings: []string{"sync.until"}},
		{name: "since after until", since: "2025-02-01", until: "2025-01-01", wantSubstrings: []string{"sync.since", "sync.until"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseConfig()
			cfg.Sync.Since = tt.since
			cfg.Sync.Until = tt.until
			err := cfg.validate()
			if err == nil {
				t.Fatal("validate() = nil, want an error")
			}
			for _, want := range tt.wantSubstrings {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want substring %q", err, want)
				}
			}
		})
	}
}

func TestMatchesMTimeRejectsMalformedBound(t *testing.T) {
	for _, tt := range []struct {
		name  string
		since string
		until string
	}{
		{name: "since", since: "not-a-date"},
		{name: "until", until: "not-a-date"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseConfig()
			cfg.Sync.Since = tt.since
			cfg.Sync.Until = tt.until
			if cfg.MatchesMTime(time.Now()) {
				t.Fatal("MatchesMTime() = true with a malformed bound")
			}
		})
	}
}

func TestLoadDateBounds(t *testing.T) {
	contents := `sftp:
  host: example.com
  user: test
  remote_path: /photos
local_path: /tmp/sync
sync:
  since: "2025-01-01"
  until: "2025-01-31"
`
	path := writeSecretTestConfig(t, contents, 0600)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Sync.Since != "2025-01-01" || cfg.Sync.Until != "2025-01-31" {
		t.Fatalf("date bounds = (%q, %q), want (2025-01-01, 2025-01-31)", cfg.Sync.Since, cfg.Sync.Until)
	}
	if !cfg.MatchesMTime(time.Date(2025, time.January, 15, 12, 0, 0, 0, time.UTC)) {
		t.Fatal("MatchesMTime() = false for a time within loaded bounds")
	}
}

func TestLoadRejectsInvalidGlobPatterns(t *testing.T) {
	tests := []struct {
		name          string
		field         string
		pattern       string
		wantSubstring string
	}{
		{name: "invalid include", field: "include", pattern: "[unclosed", wantSubstring: "sync.include"},
		{name: "invalid exclude", field: "exclude", pattern: "**/[", wantSubstring: "sync.exclude"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			contents := "sftp:\n  host: example.com\n  user: test\n  remote_path: /photos\nlocal_path: /tmp/sync\nsync:\n  " + tt.field + ":\n    - \"" + tt.pattern + "\"\n"
			path := writeSecretTestConfig(t, contents, 0600)
			_, err := Load(path)
			if err == nil {
				t.Fatal("Load succeeded with an invalid glob pattern")
			}
			if !strings.Contains(err.Error(), tt.wantSubstring) {
				t.Fatalf("error = %q, want substring %q", err, tt.wantSubstring)
			}
		})
	}
}

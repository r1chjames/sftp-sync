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

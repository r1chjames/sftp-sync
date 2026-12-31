package doctor

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r1chjames/sftp-sync/internal/apiclient"
	"github.com/r1chjames/sftp-sync/internal/daemon"
	"github.com/r1chjames/sftp-sync/internal/logfile"
)

type fakeLister struct {
	jobs []daemon.JobResponse
	err  error
}

func (f *fakeLister) ListJobs() ([]daemon.JobResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.jobs, nil
}

func validConfigYAML(name, local string) string {
	return fmt.Sprintf(`name: %s
sftp:
  host: example.com
  user: alice
  remote_path: /photos
local_path: %s
sync:
  interval: 60s
`, name, local)
}

func healthyEnv(t *testing.T) Env {
	t.Helper()
	base := t.TempDir()

	socketPath := filepath.Join(base, "daemon.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(socketPath, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })

	agentPath := filepath.Join(base, "agent.sock")
	agentListener, err := net.Listen("unix", agentPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { agentListener.Close() })

	local := filepath.Join(base, "dest")
	if err := os.MkdirAll(local, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(base, "config.yaml")
	if err := os.WriteFile(configPath, []byte(validConfigYAML("testjob", local)), 0o600); err != nil {
		t.Fatal(err)
	}

	registryPath := filepath.Join(base, "registry.json")
	registry, err := json.Marshal(map[string]any{
		"jobs": []map[string]string{
			{"id": "abc12345", "config_path": configPath},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(registryPath, registry, 0o600); err != nil {
		t.Fatal(err)
	}

	logPath := filepath.Join(base, "sftpsyncd.log")
	if err := os.WriteFile(logPath, []byte("log line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	knownHostsPath := filepath.Join(base, "known_hosts")
	if err := os.WriteFile(knownHostsPath, []byte("example.com ssh-ed25519 AAAA\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	return Env{
		Version:        "v1.0.0",
		SocketPath:     socketPath,
		RegistryPath:   registryPath,
		LogPath:        logPath,
		KnownHostsPath: knownHostsPath,
		SSHAuthSock:    agentPath,
		Client:         &fakeLister{jobs: []daemon.JobResponse{{ID: "abc12345"}}},
		FreeBytes:      func(string) (uint64, bool) { return 10 << 30, true },
	}
}

func findCheck(t *testing.T, report Report, name string) Check {
	t.Helper()
	for _, check := range report.Checks {
		if check.Name == name {
			return check
		}
	}
	t.Fatalf("check %q missing from report: %+v", name, report.Checks)
	return Check{}
}

func TestRunChecksHealthy(t *testing.T) {
	report := RunChecks(healthyEnv(t))
	if !report.OK {
		t.Fatalf("report.OK = false, want true: %+v", report.Checks)
	}
	if report.Version != "v1.0.0" {
		t.Fatalf("report.Version = %q, want v1.0.0", report.Version)
	}
	if report.Checks == nil {
		t.Fatal("report.Checks is nil, want non-nil")
	}
	for _, check := range report.Checks {
		if check.Status != StatusOK {
			t.Fatalf("check %q status = %q, want ok", check.Name, check.Status)
		}
	}
	want := []string{
		"version", "daemon", "socket", "registry", "job_configs",
		"ssh_agent", "known_hosts", "log_file", "disk_space",
	}
	if len(report.Checks) != len(want) {
		t.Fatalf("len(checks) = %d, want %d", len(report.Checks), len(want))
	}
	for i, name := range want {
		if report.Checks[i].Name != name {
			t.Fatalf("checks[%d].Name = %q, want %q", i, report.Checks[i].Name, name)
		}
	}
}

func TestRunChecksWarningOnlyIsStillOK(t *testing.T) {
	env := healthyEnv(t)
	env.Version = "dev"
	env.SSHAuthSock = ""
	if err := os.Remove(env.KnownHostsPath); err != nil {
		t.Fatal(err)
	}
	report := RunChecks(env)
	if !report.OK {
		t.Fatalf("report.OK = false, want true")
	}
	for _, name := range []string{"version", "ssh_agent", "known_hosts"} {
		if check := findCheck(t, report, name); check.Status != StatusWarn {
			t.Fatalf("check %q status = %q, want warn", name, check.Status)
		}
	}
	if fix := findCheck(t, report, "known_hosts").Fix; !strings.Contains(fix, "fix") && !strings.Contains(fix, "ssh-keyscan") {
		t.Fatalf("known_hosts fix = %q, want actionable hint", fix)
	}
}

func TestRunChecksDetectsProblems(t *testing.T) {
	tests := []struct {
		name       string
		mutate     func(t *testing.T, env *Env)
		check      string
		wantStatus string
		wantFix    string
		wantOK     bool
	}{
		{
			name: "unreachable daemon",
			mutate: func(t *testing.T, env *Env) {
				env.Client = &fakeLister{err: &apiclient.UnreachableError{Err: errors.New("connection refused")}}
			},
			check:      "daemon",
			wantStatus: StatusFail,
			wantFix:    "sftpsyncd",
			wantOK:     false,
		},
		{
			name: "corrupt registry",
			mutate: func(t *testing.T, env *Env) {
				if err := os.WriteFile(env.RegistryPath, []byte("{not json"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			check:      "registry",
			wantStatus: StatusFail,
			wantFix:    "back up",
			wantOK:     false,
		},
		{
			name: "loose socket perms",
			mutate: func(t *testing.T, env *Env) {
				if err := os.Chmod(env.SocketPath, 0o666); err != nil {
					t.Fatal(err)
				}
			},
			check:      "socket",
			wantStatus: StatusFail,
			wantFix:    "chmod 600",
			wantOK:     false,
		},
		{
			name: "invalid job config",
			mutate: func(t *testing.T, env *Env) {
				registry, err := json.Marshal(map[string]any{
					"jobs": []map[string]string{
						{"id": "abc12345", "config_path": filepath.Join(t.TempDir(), "missing.yaml")},
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(env.RegistryPath, registry, 0o644); err != nil {
					t.Fatal(err)
				}
			},
			check:      "job_configs",
			wantStatus: StatusFail,
			wantFix:    "fix the listed",
			wantOK:     false,
		},
		{
			name: "missing known_hosts",
			mutate: func(t *testing.T, env *Env) {
				if err := os.Remove(env.KnownHostsPath); err != nil {
					t.Fatal(err)
				}
			},
			check:      "known_hosts",
			wantStatus: StatusWarn,
			wantFix:    "ssh-keyscan",
			wantOK:     true,
		},
		{
			name: "oversize log file",
			mutate: func(t *testing.T, env *Env) {
				if err := os.Truncate(env.LogPath, logfile.DefaultMaxBytes+1); err != nil {
					t.Fatal(err)
				}
			},
			check:      "log_file",
			wantStatus: StatusWarn,
			wantFix:    "rotate",
			wantOK:     true,
		},
		{
			name: "low disk space",
			mutate: func(t *testing.T, env *Env) {
				env.FreeBytes = func(string) (uint64, bool) { return 512 << 20, true }
			},
			check:      "disk_space",
			wantStatus: StatusWarn,
			wantFix:    "1 GiB",
			wantOK:     true,
		},
		{
			name: "unknown disk space",
			mutate: func(t *testing.T, env *Env) {
				env.FreeBytes = func(string) (uint64, bool) { return 0, false }
			},
			check:      "disk_space",
			wantStatus: StatusWarn,
			wantFix:    "1 GiB",
			wantOK:     true,
		},
		{
			name: "unset ssh agent",
			mutate: func(t *testing.T, env *Env) {
				env.SSHAuthSock = ""
			},
			check:      "ssh_agent",
			wantStatus: StatusWarn,
			wantFix:    "ssh-agent",
			wantOK:     true,
		},
		{
			name: "missing socket",
			mutate: func(t *testing.T, env *Env) {
				if err := os.Remove(env.SocketPath); err != nil {
					t.Fatal(err)
				}
			},
			check:      "socket",
			wantStatus: StatusFail,
			wantFix:    "start sftpsyncd",
			wantOK:     false,
		},
		{
			name: "daemon client missing",
			mutate: func(t *testing.T, env *Env) {
				env.Client = nil
			},
			check:      "daemon",
			wantStatus: StatusFail,
			wantFix:    "sftpsyncd",
			wantOK:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := healthyEnv(t)
			tt.mutate(t, &env)
			report := RunChecks(env)
			if report.OK != tt.wantOK {
				t.Fatalf("report.OK = %v, want %v", report.OK, tt.wantOK)
			}
			check := findCheck(t, report, tt.check)
			if check.Status != tt.wantStatus {
				t.Fatalf("check %q status = %q, want %q", tt.check, check.Status, tt.wantStatus)
			}
			if !strings.Contains(check.Fix, tt.wantFix) {
				t.Fatalf("check %q fix = %q, want it to contain %q", tt.check, check.Fix, tt.wantFix)
			}
		})
	}
}

func TestRunChecksMissingRegistryIsOK(t *testing.T) {
	env := healthyEnv(t)
	if err := os.Remove(env.RegistryPath); err != nil {
		t.Fatal(err)
	}
	report := RunChecks(env)
	if !report.OK {
		t.Fatalf("report.OK = false, want true: %+v", report.Checks)
	}
	for _, name := range []string{"registry", "job_configs", "disk_space"} {
		if check := findCheck(t, report, name); check.Status != StatusOK {
			t.Fatalf("check %q status = %q, want ok", name, check.Status)
		}
	}
}

func TestRunChecksPlaintextPasswordWarningDoesNotLeakSecret(t *testing.T) {
	env := healthyEnv(t)
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	secret := "do-not-print-this-secret"
	yaml := fmt.Sprintf(`name: testjob
sftp:
  host: example.com
  user: alice
  password: %s
  remote_path: /photos
local_path: %s
sync:
  interval: 60s
`, secret, filepath.Join(t.TempDir(), "dest"))
	if err := os.WriteFile(configPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	registry, _ := json.Marshal(map[string]any{
		"jobs": []map[string]string{{"id": "abc12345", "config_path": configPath}},
	})
	if err := os.WriteFile(env.RegistryPath, registry, 0o600); err != nil {
		t.Fatal(err)
	}
	report := RunChecks(env)
	check := findCheck(t, report, "job_configs")
	if check.Status != StatusWarn {
		t.Fatalf("job_configs status = %q, want warn (%s)", check.Status, check.Detail)
	}
	if strings.Contains(check.Detail, secret) || strings.Contains(check.Fix, secret) {
		t.Fatalf("doctor output leaked secret: %+v", check)
	}
	if !strings.Contains(check.Detail, "plaintext") {
		t.Fatalf("job_configs detail = %q, want plaintext warning", check.Detail)
	}
}

func TestDefaultEnvUsesVersion(t *testing.T) {
	env := DefaultEnv("v9.9.9")
	if env.Version != "v9.9.9" {
		t.Fatalf("Version = %q, want v9.9.9", env.Version)
	}
	if env.FreeBytes == nil {
		t.Fatal("FreeBytes is nil")
	}
	if !strings.HasPrefix(env.RegistryPath, "/") {
		t.Fatalf("RegistryPath = %q, want absolute", env.RegistryPath)
	}
}

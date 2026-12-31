package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r1chjames/sftp-sync/internal/apiclient"
	"github.com/r1chjames/sftp-sync/internal/daemon"
	"github.com/r1chjames/sftp-sync/internal/logfile"
)

func healthyDoctorEnv(t *testing.T) doctorEnv {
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

	return doctorEnv{
		Version:        "v1.0.0",
		SocketPath:     socketPath,
		RegistryPath:   registryPath,
		LogPath:        logPath,
		KnownHostsPath: knownHostsPath,
		SSHAuthSock:    agentPath,
		Client:         &fakeClient{jobs: []daemon.JobResponse{{ID: "abc12345"}}},
		FreeBytes:      func(string) (uint64, bool) { return 10 << 30, true },
	}
}

func withDoctorEnv(t *testing.T, env doctorEnv) {
	t.Helper()
	old := doctorEnvForCLI
	doctorEnvForCLI = func() doctorEnv { return env }
	t.Cleanup(func() { doctorEnvForCLI = old })
}

func findCheck(t *testing.T, report doctorReport, name string) doctorCheck {
	t.Helper()
	for _, check := range report.Checks {
		if check.Name == name {
			return check
		}
	}
	t.Fatalf("check %q missing from report: %+v", name, report.Checks)
	return doctorCheck{}
}

func TestDoctorHealthyHuman(t *testing.T) {
	env := healthyDoctorEnv(t)
	withDoctorEnv(t, env)

	var out, errOut bytes.Buffer
	code := runDoctor(nil, &out, &errOut, nil)
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, errOut.String())
	}
	if errOut.String() != "" {
		t.Fatalf("stderr = %q, want no output", errOut.String())
	}
	stdout := out.String()
	if !strings.Contains(stdout, "[OK]") {
		t.Fatalf("stdout missing [OK]:\n%s", stdout)
	}
	for _, name := range []string{
		"version", "daemon", "socket", "registry", "job_configs",
		"ssh_agent", "known_hosts", "log_file", "disk_space",
	} {
		if !strings.Contains(stdout, name) {
			t.Fatalf("stdout missing check %q:\n%s", name, stdout)
		}
	}
	for _, unwanted := range []string{"[WARN]", "[FAIL]"} {
		if strings.Contains(stdout, unwanted) {
			t.Fatalf("stdout contains %q:\n%s", unwanted, stdout)
		}
	}
}

func TestDoctorHealthyJSON(t *testing.T) {
	env := healthyDoctorEnv(t)
	withDoctorEnv(t, env)

	var out, errOut bytes.Buffer
	code := runDoctor([]string{"--json"}, &out, &errOut, nil)
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, errOut.String())
	}
	if errOut.String() != "" {
		t.Fatalf("stderr = %q, want no output", errOut.String())
	}

	var report doctorReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON %q: %v", out.String(), err)
	}
	if !report.OK {
		t.Fatalf("report.OK = false, want true")
	}
	if report.Version != "v1.0.0" {
		t.Fatalf("report.Version = %q, want v1.0.0", report.Version)
	}
	if report.Checks == nil {
		t.Fatal("report.Checks is nil, want non-nil")
	}
	if len(report.Checks) < 9 {
		t.Fatalf("len(report.Checks) = %d, want >= 9", len(report.Checks))
	}
	for _, check := range report.Checks {
		if check.Status != doctorStatusOK {
			t.Fatalf("check %q status = %q, want ok", check.Name, check.Status)
		}
	}
}

func TestDoctorWarningsOnlyExitZero(t *testing.T) {
	env := healthyDoctorEnv(t)
	env.Version = "dev"
	env.SSHAuthSock = ""
	if err := os.Remove(env.KnownHostsPath); err != nil {
		t.Fatal(err)
	}
	withDoctorEnv(t, env)

	var out, errOut bytes.Buffer
	code := runDoctor(nil, &out, &errOut, nil)
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, errOut.String())
	}
	stdout := out.String()
	if !strings.Contains(stdout, "[WARN]") {
		t.Fatalf("stdout missing [WARN]:\n%s", stdout)
	}
	if !strings.Contains(stdout, "fix:") {
		t.Fatalf("stdout missing fix hint:\n%s", stdout)
	}
	if report := runDoctorChecks(env); !report.OK {
		t.Fatalf("runDoctorChecks(env).OK = false, want true")
	}
}

func TestDoctorDetectsProblems(t *testing.T) {
	tests := []struct {
		name       string
		mutate     func(t *testing.T, env *doctorEnv)
		check      string
		wantStatus string
		wantFix    string
		wantExit   int
	}{
		{
			name: "unreachable daemon",
			mutate: func(t *testing.T, env *doctorEnv) {
				env.Client = &fakeClient{err: &apiclient.UnreachableError{Err: errors.New("connection refused")}}
			},
			check:      "daemon",
			wantStatus: doctorStatusFail,
			wantFix:    "sftpsyncd",
			wantExit:   exitFailure,
		},
		{
			name: "corrupt registry",
			mutate: func(t *testing.T, env *doctorEnv) {
				if err := os.WriteFile(env.RegistryPath, []byte("{not json"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			check:      "registry",
			wantStatus: doctorStatusFail,
			wantFix:    "back up",
			wantExit:   exitFailure,
		},
		{
			name: "loose socket perms",
			mutate: func(t *testing.T, env *doctorEnv) {
				if err := os.Chmod(env.SocketPath, 0o666); err != nil {
					t.Fatal(err)
				}
			},
			check:      "socket",
			wantStatus: doctorStatusFail,
			wantFix:    "chmod 600",
			wantExit:   exitFailure,
		},
		{
			name: "invalid job config",
			mutate: func(t *testing.T, env *doctorEnv) {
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
			wantStatus: doctorStatusFail,
			wantFix:    "fix the listed",
			wantExit:   exitFailure,
		},
		{
			name: "missing known_hosts",
			mutate: func(t *testing.T, env *doctorEnv) {
				if err := os.Remove(env.KnownHostsPath); err != nil {
					t.Fatal(err)
				}
			},
			check:      "known_hosts",
			wantStatus: doctorStatusWarn,
			wantFix:    "ssh-keyscan",
			wantExit:   exitOK,
		},
		{
			name: "oversize log file",
			mutate: func(t *testing.T, env *doctorEnv) {
				if err := os.Truncate(env.LogPath, logfile.DefaultMaxBytes+1); err != nil {
					t.Fatal(err)
				}
			},
			check:      "log_file",
			wantStatus: doctorStatusWarn,
			wantFix:    "rotate",
			wantExit:   exitOK,
		},
		{
			name: "low disk space",
			mutate: func(t *testing.T, env *doctorEnv) {
				env.FreeBytes = func(string) (uint64, bool) { return 512 << 20, true }
			},
			check:      "disk_space",
			wantStatus: doctorStatusWarn,
			wantFix:    "1 GiB",
			wantExit:   exitOK,
		},
		{
			name: "unknown disk space",
			mutate: func(t *testing.T, env *doctorEnv) {
				env.FreeBytes = func(string) (uint64, bool) { return 0, false }
			},
			check:      "disk_space",
			wantStatus: doctorStatusWarn,
			wantFix:    "1 GiB",
			wantExit:   exitOK,
		},
		{
			name: "unset ssh agent",
			mutate: func(t *testing.T, env *doctorEnv) {
				env.SSHAuthSock = ""
			},
			check:      "ssh_agent",
			wantStatus: doctorStatusWarn,
			wantFix:    "ssh-agent",
			wantExit:   exitOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := healthyDoctorEnv(t)
			tt.mutate(t, &env)

			report := runDoctorChecks(env)
			check := findCheck(t, report, tt.check)
			if check.Status != tt.wantStatus {
				t.Fatalf("check %q status = %q, want %q", tt.check, check.Status, tt.wantStatus)
			}
			if !strings.Contains(check.Fix, tt.wantFix) {
				t.Fatalf("check %q fix = %q, want it to contain %q", tt.check, check.Fix, tt.wantFix)
			}

			withDoctorEnv(t, env)
			var out, errOut bytes.Buffer
			code := runDoctor(nil, &out, &errOut, nil)
			if code != tt.wantExit {
				t.Fatalf("exit code = %d, want %d (stdout %q, stderr %q)", code, tt.wantExit, out.String(), errOut.String())
			}
		})
	}
}

func TestDoctorMissingRegistryIsOK(t *testing.T) {
	env := healthyDoctorEnv(t)
	if err := os.Remove(env.RegistryPath); err != nil {
		t.Fatal(err)
	}

	report := runDoctorChecks(env)
	if !report.OK {
		t.Fatalf("report.OK = false, want true: %+v", report.Checks)
	}
	for _, name := range []string{"registry", "job_configs", "disk_space"} {
		if check := findCheck(t, report, name); check.Status != doctorStatusOK {
			t.Fatalf("check %q status = %q, want ok", name, check.Status)
		}
	}

	withDoctorEnv(t, env)
	var out, errOut bytes.Buffer
	if code := runDoctor(nil, &out, &errOut, nil); code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, errOut.String())
	}
}

func TestDoctorRejectsBadArgs(t *testing.T) {
	env := healthyDoctorEnv(t)
	withDoctorEnv(t, env)

	for _, args := range [][]string{{"--bogus"}, {"extra"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := runDoctor(args, &out, &errOut, nil)
			if code != exitUsage {
				t.Fatalf("exit code = %d, want %d", code, exitUsage)
			}
			if out.String() != "" {
				t.Fatalf("stdout = %q, want no output", out.String())
			}
			if !strings.Contains(errOut.String(), "usage: sftpsync doctor") {
				t.Fatalf("stderr = %q, want usage line", errOut.String())
			}
		})
	}
}

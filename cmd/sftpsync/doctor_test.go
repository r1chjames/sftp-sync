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
	"github.com/r1chjames/sftp-sync/internal/doctor"
)

func healthyDoctorEnv(t *testing.T) doctor.Env {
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

	return doctor.Env{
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

func withDoctorEnv(t *testing.T, env doctor.Env) {
	t.Helper()
	old := doctorEnvForCLI
	doctorEnvForCLI = func() doctor.Env { return env }
	t.Cleanup(func() { doctorEnvForCLI = old })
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

	var report doctor.Report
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
		if check.Status != doctor.StatusOK {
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
}

func TestDoctorFailureExitCodeAndClientInjection(t *testing.T) {
	env := healthyDoctorEnv(t)
	withDoctorEnv(t, env)

	c := &fakeClient{err: &apiclient.UnreachableError{Err: errors.New("connection refused")}}
	var out, errOut bytes.Buffer
	code := runDoctor(nil, &out, &errOut, c)
	if code != exitFailure {
		t.Fatalf("exit code = %d, want %d (stdout %q)", code, exitFailure, out.String())
	}
	if !strings.Contains(out.String(), "[FAIL] daemon") {
		t.Fatalf("stdout missing daemon failure:\n%s", out.String())
	}
	if len(c.calls) == 0 || c.calls[0] != "list" {
		t.Fatalf("client calls = %v, want list", c.calls)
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

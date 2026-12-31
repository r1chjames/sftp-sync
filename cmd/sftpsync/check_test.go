package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r1chjames/sftp-sync/internal/config"
	"github.com/r1chjames/sftp-sync/internal/syncer"
)

func writeCheckConfig(t *testing.T, content string, perm os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, perm); err != nil {
		t.Fatal(err)
	}
	return path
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

func withDryRun(t *testing.T, fn func(context.Context, *config.Config) syncer.DryRunResult) {
	t.Helper()
	old := dryRunForCLI
	dryRunForCLI = fn
	t.Cleanup(func() { dryRunForCLI = old })
}

func TestUsageListsValidateAndTest(t *testing.T) {
	for _, want := range []string{"  validate", "  test"} {
		if !strings.Contains(usageText, want) {
			t.Fatalf("usageText missing %q:\n%s", want, usageText)
		}
	}
}

func TestValidateValidWithoutDaemon(t *testing.T) {
	local := filepath.Join(t.TempDir(), "dest")
	path := writeCheckConfig(t, validConfigYAML("testjob", local), 0o600)
	c := &fakeClient{err: errors.New("daemon must not be contacted")}

	code, stdout, stderr := runCLI(t, c, "validate", path)
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	for _, want := range []string{"config valid: " + path, "name: testjob"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "warning:") {
		t.Fatalf("stdout contains an unexpected warning:\n%s", stdout)
	}
	if stderr != "" {
		t.Fatalf("stderr = %q, want no output", stderr)
	}
	if len(c.calls) != 0 {
		t.Fatalf("client was called with %v", c.calls)
	}
}

func TestValidateJSONFlag(t *testing.T) {
	local := filepath.Join(t.TempDir(), "dest")
	path := writeCheckConfig(t, validConfigYAML("testjob", local), 0o600)

	for _, args := range [][]string{{"validate", "--json", path}, {"validate", path, "--json"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			c := &fakeClient{err: errors.New("daemon must not be contacted")}
			code, stdout, stderr := runCLI(t, c, args...)
			if code != exitOK {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
			}
			if stderr != "" {
				t.Fatalf("stderr = %q, want no output", stderr)
			}

			var out validateOutput
			if err := json.Unmarshal([]byte(stdout), &out); err != nil {
				t.Fatalf("invalid JSON %q: %v", stdout, err)
			}
			if !out.Valid || out.ConfigPath != path || out.Name != "testjob" || out.Error != "" {
				t.Fatalf("output = %+v", out)
			}
			if out.Warnings == nil || len(out.Warnings) != 0 {
				t.Fatalf("warnings = %#v, want non-nil empty slice", out.Warnings)
			}
			if len(c.calls) != 0 {
				t.Fatalf("client was called with %v", c.calls)
			}
		})
	}
}

func TestValidateInvalidConfig(t *testing.T) {
	local := filepath.Join(t.TempDir(), "dest")
	content := strings.Replace(validConfigYAML("testjob", local), "  host: example.com\n", "", 1)
	path := writeCheckConfig(t, content, 0o600)

	t.Run("human", func(t *testing.T) {
		c := &fakeClient{err: errors.New("daemon must not be contacted")}
		code, stdout, stderr := runCLI(t, c, "validate", path)
		if code != exitFailure {
			t.Fatalf("exit code = %d, want %d", code, exitFailure)
		}
		if stdout != "" {
			t.Fatalf("stdout = %q, want no output", stdout)
		}
		if !strings.Contains(stderr, "sftp.host is required") {
			t.Fatalf("stderr = %q", stderr)
		}
		if len(c.calls) != 0 {
			t.Fatalf("client was called with %v", c.calls)
		}
	})

	t.Run("json", func(t *testing.T) {
		c := &fakeClient{err: errors.New("daemon must not be contacted")}
		code, stdout, stderr := runCLI(t, c, "validate", "--json", path)
		if code != exitFailure {
			t.Fatalf("exit code = %d, want %d", code, exitFailure)
		}
		if stderr != "" {
			t.Fatalf("stderr = %q, want no output", stderr)
		}

		var out validateOutput
		if err := json.Unmarshal([]byte(stdout), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout, err)
		}
		if out.Valid || !strings.Contains(out.Error, "sftp.host is required") || out.ConfigPath != path {
			t.Fatalf("output = %+v", out)
		}
		if out.Warnings == nil || len(out.Warnings) != 0 {
			t.Fatalf("warnings = %#v, want non-nil empty slice", out.Warnings)
		}
		if len(c.calls) != 0 {
			t.Fatalf("client was called with %v", c.calls)
		}
	})
}

func TestValidateWarnings(t *testing.T) {
	local := filepath.Join(t.TempDir(), "dest")
	content := validConfigYAML("testjob", local)
	content = strings.Replace(content, "sftp:\n", "sftp:\n  password: secret\n", 1)
	path := writeCheckConfig(t, content, 0o644)

	t.Run("human", func(t *testing.T) {
		c := &fakeClient{err: errors.New("daemon must not be contacted")}
		code, stdout, stderr := runCLI(t, c, "validate", path)
		if code != exitOK {
			t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
		}
		for _, want := range []string{"warning:", "sftp.password", "chmod 600"} {
			if !strings.Contains(stdout, want) {
				t.Fatalf("stdout missing %q:\n%s", want, stdout)
			}
		}
		if len(c.calls) != 0 {
			t.Fatalf("client was called with %v", c.calls)
		}
	})

	t.Run("json", func(t *testing.T) {
		c := &fakeClient{err: errors.New("daemon must not be contacted")}
		code, stdout, stderr := runCLI(t, c, "validate", "--json", path)
		if code != exitOK {
			t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
		}
		if stderr != "" {
			t.Fatalf("stderr = %q, want no output", stderr)
		}

		var out validateOutput
		if err := json.Unmarshal([]byte(stdout), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout, err)
		}
		if !out.Valid || out.Error != "" {
			t.Fatalf("output = %+v", out)
		}
		if len(out.Warnings) != 2 {
			t.Fatalf("warnings = %v, want two", out.Warnings)
		}
		joined := strings.Join(out.Warnings, "\n")
		for _, want := range []string{"sftp.password", "permissions"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("warnings missing %q: %v", want, out.Warnings)
			}
		}
		if len(c.calls) != 0 {
			t.Fatalf("client was called with %v", c.calls)
		}
	})
}

func TestValidateRejectsBadArgs(t *testing.T) {
	path1 := writeCheckConfig(t, validConfigYAML("testjob", filepath.Join(t.TempDir(), "dest")), 0o600)
	path2 := writeCheckConfig(t, validConfigYAML("testjob", filepath.Join(t.TempDir(), "dest")), 0o600)
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "missing path", args: []string{"validate"}, want: "usage: sftpsync validate"},
		{name: "unknown flag", args: []string{"validate", "--bogus", path1}, want: "usage: sftpsync validate"},
		{name: "extra path", args: []string{"validate", path1, path2}, want: "unexpected argument"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &fakeClient{err: errors.New("daemon must not be contacted")}
			code, _, stderr := runCLI(t, c, tt.args...)
			if code != exitUsage {
				t.Fatalf("exit code = %d, want %d", code, exitUsage)
			}
			if !strings.Contains(stderr, tt.want) {
				t.Fatalf("stderr = %q, want %q", stderr, tt.want)
			}
			if len(c.calls) != 0 {
				t.Fatalf("client was called with %v", c.calls)
			}
		})
	}
}

func TestTestCommandHumanSuccess(t *testing.T) {
	local := filepath.Join(t.TempDir(), "dest")
	path := writeCheckConfig(t, validConfigYAML("testjob", local), 0o600)
	var gotLocal string
	withDryRun(t, func(_ context.Context, cfg *config.Config) syncer.DryRunResult {
		gotLocal = cfg.LocalPath
		return syncer.DryRunResult{
			Connected:           true,
			RemoteFiles:         5,
			EligibleFiles:       3,
			EligibleBytes:       2048,
			Sample:              []syncer.DryRunFile{{Path: "/photos/a.jpg", Size: 1024}, {Path: "/photos/b.jpg", Size: 1024}},
			DestinationPath:     cfg.LocalPath,
			DestinationWritable: true,
			FreeBytes:           1 << 30,
			FreeSpaceKnown:      true,
			FreeSpaceSufficient: true,
			Warnings:            []string{"remote scan incomplete: 1 path"},
		}
	})
	c := &fakeClient{err: errors.New("daemon must not be contacted")}

	code, stdout, stderr := runCLI(t, c, "test", path)
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	if stderr != "" {
		t.Fatalf("stderr = %q, want no output", stderr)
	}
	for _, want := range []string{
		"connected: yes",
		"remote files: 5 (eligible: 3, bytes: 2.0 KB)",
		"destination: " + local + " (writable)",
		"(sufficient)",
		"/photos/a.jpg",
		"warning: remote scan incomplete",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout missing %q:\n%s", want, stdout)
		}
	}
	if gotLocal != local {
		t.Fatalf("dry run local path = %q, want %q", gotLocal, local)
	}
	if len(c.calls) != 0 {
		t.Fatalf("client was called with %v", c.calls)
	}
}

func TestTestCommandJSONFlagBeforeAndAfter(t *testing.T) {
	local := filepath.Join(t.TempDir(), "dest")
	path := writeCheckConfig(t, validConfigYAML("testjob", local), 0o600)
	var gotLocal string
	withDryRun(t, func(_ context.Context, cfg *config.Config) syncer.DryRunResult {
		gotLocal = cfg.LocalPath
		return syncer.DryRunResult{
			Connected:           true,
			RemoteFiles:         5,
			EligibleFiles:       3,
			EligibleBytes:       2048,
			Sample:              []syncer.DryRunFile{{Path: "/photos/a.jpg", Size: 1024}, {Path: "/photos/b.jpg", Size: 1024}},
			DestinationPath:     cfg.LocalPath,
			DestinationWritable: true,
			FreeBytes:           1 << 30,
			FreeSpaceKnown:      true,
			FreeSpaceSufficient: true,
			Warnings:            []string{"remote scan incomplete: 1 path"},
		}
	})

	for _, args := range [][]string{{"test", "--json", path}, {"test", path, "--json"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			gotLocal = ""
			c := &fakeClient{err: errors.New("daemon must not be contacted")}
			code, stdout, stderr := runCLI(t, c, args...)
			if code != exitOK {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
			}
			if stderr != "" {
				t.Fatalf("stderr = %q, want no output", stderr)
			}

			var out testOutput
			if err := json.Unmarshal([]byte(stdout), &out); err != nil {
				t.Fatalf("invalid JSON %q: %v", stdout, err)
			}
			if !out.OK || !out.Valid || out.ConfigPath != path || out.Name != "testjob" || out.Error != "" {
				t.Fatalf("output = %+v", out)
			}
			if !out.Connected || out.RemoteFiles != 5 || out.EligibleFiles != 3 || out.EligibleBytes != 2048 {
				t.Fatalf("output = %+v", out)
			}
			if len(out.Sample) != 2 || !out.DestinationWritable || !out.FreeSpaceKnown || !out.FreeSpaceSufficient {
				t.Fatalf("output = %+v", out)
			}
			if len(out.Warnings) != 1 {
				t.Fatalf("warnings = %v, want one", out.Warnings)
			}
			if gotLocal != local {
				t.Fatalf("dry run local path = %q, want %q", gotLocal, local)
			}
			if len(c.calls) != 0 {
				t.Fatalf("client was called with %v", c.calls)
			}
		})
	}
}

func TestTestCommandInvalidConfig(t *testing.T) {
	local := filepath.Join(t.TempDir(), "dest")
	content := strings.Replace(validConfigYAML("testjob", local), "  host: example.com\n", "", 1)
	path := writeCheckConfig(t, content, 0o600)
	called := false
	withDryRun(t, func(context.Context, *config.Config) syncer.DryRunResult {
		called = true
		return syncer.DryRunResult{}
	})

	t.Run("human", func(t *testing.T) {
		c := &fakeClient{err: errors.New("daemon must not be contacted")}
		code, stdout, stderr := runCLI(t, c, "test", path)
		if code != exitFailure {
			t.Fatalf("exit code = %d, want %d", code, exitFailure)
		}
		if stdout != "" {
			t.Fatalf("stdout = %q, want no output", stdout)
		}
		for _, want := range []string{"invalid config", "sftp.host is required"} {
			if !strings.Contains(stderr, want) {
				t.Fatalf("stderr missing %q: %q", want, stderr)
			}
		}
		if len(c.calls) != 0 {
			t.Fatalf("client was called with %v", c.calls)
		}
	})

	t.Run("json", func(t *testing.T) {
		c := &fakeClient{err: errors.New("daemon must not be contacted")}
		code, stdout, stderr := runCLI(t, c, "test", "--json", path)
		if code != exitFailure {
			t.Fatalf("exit code = %d, want %d", code, exitFailure)
		}
		if stderr != "" {
			t.Fatalf("stderr = %q, want no output", stderr)
		}

		var out testOutput
		if err := json.Unmarshal([]byte(stdout), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout, err)
		}
		if out.OK || out.Valid || !strings.Contains(out.Error, "sftp.host is required") {
			t.Fatalf("output = %+v", out)
		}
		if out.Sample == nil || len(out.Sample) != 0 {
			t.Fatalf("sample = %#v, want non-nil empty slice", out.Sample)
		}
		if out.Warnings == nil || len(out.Warnings) != 0 {
			t.Fatalf("warnings = %#v, want non-nil empty slice", out.Warnings)
		}
		if len(c.calls) != 0 {
			t.Fatalf("client was called with %v", c.calls)
		}
	})
	if called {
		t.Fatal("dry run was called for an invalid config")
	}
}

func TestTestCommandDryRunFailure(t *testing.T) {
	local := filepath.Join(t.TempDir(), "dest")
	path := writeCheckConfig(t, validConfigYAML("testjob", local), 0o600)
	withDryRun(t, func(context.Context, *config.Config) syncer.DryRunResult {
		return syncer.DryRunResult{
			Connected: false,
			Error:     "connect: host key MISMATCH",
			Warnings:  []string{"remote scan incomplete: 1 path"},
		}
	})

	t.Run("human", func(t *testing.T) {
		c := &fakeClient{err: errors.New("daemon must not be contacted")}
		code, stdout, stderr := runCLI(t, c, "test", path)
		if code != exitFailure {
			t.Fatalf("exit code = %d, want %d", code, exitFailure)
		}
		if stdout != "" {
			t.Fatalf("stdout = %q, want no output", stdout)
		}
		for _, want := range []string{"test failed:", "host key MISMATCH", "remote scan incomplete: 1 path"} {
			if !strings.Contains(stderr, want) {
				t.Fatalf("stderr missing %q: %q", want, stderr)
			}
		}
		if len(c.calls) != 0 {
			t.Fatalf("client was called with %v", c.calls)
		}
	})

	t.Run("json", func(t *testing.T) {
		c := &fakeClient{err: errors.New("daemon must not be contacted")}
		code, stdout, stderr := runCLI(t, c, "test", "--json", path)
		if code != exitFailure {
			t.Fatalf("exit code = %d, want %d", code, exitFailure)
		}
		if stderr != "" {
			t.Fatalf("stderr = %q, want no output", stderr)
		}

		var out testOutput
		if err := json.Unmarshal([]byte(stdout), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout, err)
		}
		if out.OK || out.Connected || !strings.Contains(out.Error, "host key MISMATCH") {
			t.Fatalf("output = %+v", out)
		}
		if len(out.Warnings) != 1 {
			t.Fatalf("warnings = %v, want one", out.Warnings)
		}
		if len(c.calls) != 0 {
			t.Fatalf("client was called with %v", c.calls)
		}
	})
}

func TestTestCommandRejectsBadArgs(t *testing.T) {
	path1 := writeCheckConfig(t, validConfigYAML("testjob", filepath.Join(t.TempDir(), "dest")), 0o600)
	path2 := writeCheckConfig(t, validConfigYAML("testjob", filepath.Join(t.TempDir(), "dest")), 0o600)
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "missing path", args: []string{"test"}, want: "usage: sftpsync test"},
		{name: "unknown flag", args: []string{"test", "--bogus", path1}, want: "usage: sftpsync test"},
		{name: "extra path", args: []string{"test", path1, path2}, want: "unexpected argument"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &fakeClient{err: errors.New("daemon must not be contacted")}
			code, _, stderr := runCLI(t, c, tt.args...)
			if code != exitUsage {
				t.Fatalf("exit code = %d, want %d", code, exitUsage)
			}
			if !strings.Contains(stderr, tt.want) {
				t.Fatalf("stderr = %q, want %q", stderr, tt.want)
			}
			if len(c.calls) != 0 {
				t.Fatalf("client was called with %v", c.calls)
			}
		})
	}
}

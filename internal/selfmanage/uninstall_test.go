package selfmanage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type uninstallFixture struct {
	env           Env
	home          string
	binDir        string
	dataDir       string
	configDir     string
	unitFile      string
	out           bytes.Buffer
	errOut        bytes.Buffer
	runnerCalls   []string
	shutdownCalls int
}

func newUninstallFixture(t *testing.T, osName string) *uninstallFixture {
	t.Helper()
	home := t.TempDir()
	binDir := filepath.Join(home, "bin")
	writeExecutable(t, filepath.Join(binDir, "sftpsync"), "sync")
	writeExecutable(t, filepath.Join(binDir, "sftpsyncd"), "daemon")
	dataDir := filepath.Join(home, ".local", "share", "sftpsync")
	configDir := filepath.Join(home, ".config", "sftpsync")
	writeExecutable(t, filepath.Join(dataDir, "registry.json"), "{}")
	writeExecutable(t, filepath.Join(configDir, "config.yaml"), "x")

	f := &uninstallFixture{
		home:      home,
		binDir:    binDir,
		dataDir:   dataDir,
		configDir: configDir,
	}
	f.env = Env{
		OS:      osName,
		Arch:    "amd64",
		HomeDir: home,
		BinDir:  binDir,
		Runner: func(name string, args ...string) error {
			f.runnerCalls = append(f.runnerCalls, strings.Join(append([]string{name}, args...), " "))
			return nil
		},
		Shutdown: func() error {
			f.shutdownCalls++
			return nil
		},
		Stdout: &f.out,
		Stderr: &f.errOut,
		Stdin:  strings.NewReader(""),
	}
	if osName == "linux" {
		f.unitFile = filepath.Join(home, ".config", "systemd", "user", "sftpsyncd.service")
		if err := os.MkdirAll(filepath.Dir(f.unitFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f.unitFile, []byte("[Unit]"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestUninstallWithoutPurgeRemovesServiceAndBinaries(t *testing.T) {
	f := newUninstallFixture(t, "linux")
	if err := Uninstall(f.env, UninstallOptions{}); err != nil {
		t.Fatalf("Uninstall error: %v", err)
	}
	if f.shutdownCalls != 1 {
		t.Fatalf("shutdown calls = %d, want 1", f.shutdownCalls)
	}
	if pathExists(filepath.Join(f.binDir, "sftpsync")) || pathExists(filepath.Join(f.binDir, "sftpsyncd")) {
		t.Fatal("binaries were not removed")
	}
	if pathExists(f.unitFile) {
		t.Fatal("systemd unit was not removed")
	}
	wantCalls := []string{
		"systemctl --user disable --now sftpsyncd",
		"systemctl --user daemon-reload",
	}
	if strings.Join(f.runnerCalls, "\n") != strings.Join(wantCalls, "\n") {
		t.Fatalf("runner calls = %v, want %v", f.runnerCalls, wantCalls)
	}
	if !pathExists(filepath.Join(f.dataDir, "registry.json")) {
		t.Fatal("data directory was not preserved")
	}
	if !pathExists(filepath.Join(f.configDir, "config.yaml")) {
		t.Fatal("config directory was not preserved")
	}
	if !strings.Contains(f.out.String(), "preserved") {
		t.Fatalf("output missing preservation note:\n%s", f.out.String())
	}

	// A second run must be a clean no-op for the already-removed unit/binaries.
	if err := Uninstall(f.env, UninstallOptions{}); err != nil {
		t.Fatalf("second Uninstall error: %v", err)
	}
	if len(f.runnerCalls) != len(wantCalls) {
		t.Fatalf("second run called runner again: %v", f.runnerCalls)
	}
	if !pathExists(f.dataDir) || !pathExists(f.configDir) {
		t.Fatal("data/config should still be preserved")
	}
}

func TestUninstallPurgeRequiresConfirmation(t *testing.T) {
	tests := []struct {
		name        string
		input       string
		wantAbort   bool
		wantDeleted bool
	}{
		{name: "declined", input: "n\n", wantAbort: true},
		{name: "empty input", input: "", wantAbort: true},
		{name: "accepted yes", input: "yes\n", wantDeleted: true},
		{name: "accepted y", input: "y\n", wantDeleted: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newUninstallFixture(t, "linux")
			f.env.Stdin = strings.NewReader(tt.input)
			err := Uninstall(f.env, UninstallOptions{Purge: true})
			if tt.wantAbort {
				if !errors.Is(err, ErrUninstallCancelled) {
					t.Fatalf("error = %v, want ErrUninstallCancelled", err)
				}
				if !pathExists(f.dataDir) || !pathExists(f.configDir) {
					t.Fatal("data/config deleted despite declined confirmation")
				}
				if !pathExists(filepath.Join(f.binDir, "sftpsync")) {
					t.Fatal("binaries removed despite declined confirmation")
				}
				if f.shutdownCalls != 0 {
					t.Fatalf("shutdown called %d times on aborted uninstall", f.shutdownCalls)
				}
				return
			}
			if err != nil {
				t.Fatalf("Uninstall error: %v", err)
			}
			if !tt.wantDeleted {
				t.Fatal("test case did not expect deletion")
			}
			if pathExists(f.dataDir) || pathExists(f.configDir) {
				t.Fatal("data/config directories were not removed")
			}
			if pathExists(filepath.Join(f.binDir, "sftpsync")) || pathExists(f.unitFile) {
				t.Fatal("binaries or unit file were not removed")
			}
		})
	}
}

func TestUninstallPurgeYesSkipsPrompt(t *testing.T) {
	f := newUninstallFixture(t, "linux")
	// Input would decline if a prompt were shown.
	f.env.Stdin = strings.NewReader("n\n")
	if err := Uninstall(f.env, UninstallOptions{Purge: true, Yes: true}); err != nil {
		t.Fatalf("Uninstall error: %v", err)
	}
	if pathExists(f.dataDir) || pathExists(f.configDir) {
		t.Fatal("data/config directories were not removed")
	}
	if strings.Contains(f.out.String(), "Continue?") {
		t.Fatalf("--yes should not prompt:\n%s", f.out.String())
	}
}

func TestUninstallDarwinRemovesLaunchAgentAndApp(t *testing.T) {
	f := newUninstallFixture(t, "darwin")
	plist := filepath.Join(f.home, "Library", "LaunchAgents", "com.r1chjames.sftpsyncd.plist")
	if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plist, []byte("plist"), 0o644); err != nil {
		t.Fatal(err)
	}
	appPath := filepath.Join(f.home, "Applications", "sftpsyncbar.app")
	writeExecutable(t, filepath.Join(appPath, "Contents", "MacOS", "sftpsyncbar"), "app")
	f.env.AppPath = appPath

	if err := Uninstall(f.env, UninstallOptions{}); err != nil {
		t.Fatalf("Uninstall error: %v", err)
	}
	if pathExists(plist) {
		t.Fatal("LaunchAgent plist was not removed")
	}
	if pathExists(appPath) {
		t.Fatal("sftpsyncbar.app was not removed")
	}
	if len(f.runnerCalls) != 1 {
		t.Fatalf("runner calls = %v, want one launchctl bootout", f.runnerCalls)
	}
	if !strings.HasPrefix(f.runnerCalls[0], "launchctl bootout gui/") || !strings.HasSuffix(f.runnerCalls[0], plist) {
		t.Fatalf("runner call = %q, want launchctl bootout of %s", f.runnerCalls[0], plist)
	}
	if !pathExists(f.dataDir) || !pathExists(f.configDir) {
		t.Fatal("data/config should be preserved without --purge")
	}
}

func TestUninstallIgnoresShutdownErrors(t *testing.T) {
	f := newUninstallFixture(t, "linux")
	f.env.Shutdown = func() error { return errors.New("daemon unreachable") }
	if err := Uninstall(f.env, UninstallOptions{}); err != nil {
		t.Fatalf("Uninstall should ignore shutdown error, got: %v", err)
	}
	if pathExists(filepath.Join(f.binDir, "sftpsync")) {
		t.Fatal("binary was not removed after shutdown error")
	}
}

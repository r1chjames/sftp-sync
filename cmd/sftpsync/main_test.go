package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r1chjames/sftp-sync/internal/apiclient"
	"github.com/r1chjames/sftp-sync/internal/daemon"
	"github.com/r1chjames/sftp-sync/internal/selfmanage"
	"github.com/r1chjames/sftp-sync/internal/state"
)

func TestFormatBatch(t *testing.T) {
	tests := []struct {
		name   string
		status daemon.StatusResponse
		want   string
	}{
		{name: "no batch", status: daemon.StatusResponse{}, want: "-"},
		{
			name: "active batch",
			status: daemon.StatusResponse{
				BatchTotal: 5,
				Completed:  2,
				Failed:     1,
				Remaining:  2,
			},
			want: "2/5 complete, 1 failed, 2 remaining",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatBatch(tt.status); got != tt.want {
				t.Fatalf("formatBatch() = %q, want %q", got, tt.want)
			}
		})
	}
}

// fakeClient is a jobClient that records calls and returns canned results, so
// command dispatch can be tested without a daemon.
type fakeClient struct {
	jobs           []daemon.JobResponse
	err            error
	calls          []string
	lastID         string
	historyPages   map[string]state.HistoryPage
	historyErr     error
	historyOutcome string
	historyLimit   int
	historyCursor  string
	historyCalls   []historyCall
}

type historyCall struct {
	id      string
	outcome string
	limit   int
	cursor  string
}

func (f *fakeClient) record(call, id string) {
	f.calls = append(f.calls, call)
	f.lastID = id
}

func (f *fakeClient) AddJob(configPath string) (daemon.JobResponse, error) {
	f.record("add", configPath)
	if f.err != nil {
		return daemon.JobResponse{}, f.err
	}
	return daemon.JobResponse{ID: "abc12345", ConfigPath: configPath}, nil
}

func (f *fakeClient) ListJobs() ([]daemon.JobResponse, error) {
	f.record("list", "")
	if f.err != nil {
		return nil, f.err
	}
	return f.jobs, nil
}

func (f *fakeClient) RemoveJob(id string) error {
	f.record("remove", id)
	return f.err
}

func (f *fakeClient) SyncJob(id string) (daemon.JobResponse, error) {
	f.record("sync", id)
	if f.err != nil {
		return daemon.JobResponse{}, f.err
	}
	return daemon.JobResponse{ID: id, Status: daemon.StatusResponse{Phase: "scanning"}}, nil
}

func (f *fakeClient) PauseJob(id string) (daemon.JobResponse, error) {
	f.record("pause", id)
	if f.err != nil {
		return daemon.JobResponse{}, f.err
	}
	return daemon.JobResponse{ID: id, Status: daemon.StatusResponse{Phase: "paused", Paused: true}}, nil
}

func (f *fakeClient) ResumeJob(id string) (daemon.JobResponse, error) {
	f.record("resume", id)
	if f.err != nil {
		return daemon.JobResponse{}, f.err
	}
	return daemon.JobResponse{ID: id, Status: daemon.StatusResponse{Phase: "scanning"}}, nil
}

func (f *fakeClient) ReloadJob(id string) (daemon.JobResponse, error) {
	f.record("reload", id)
	if f.err != nil {
		return daemon.JobResponse{}, f.err
	}
	return daemon.JobResponse{ID: id, Status: daemon.StatusResponse{Phase: "idle"}}, nil
}

func (f *fakeClient) JobHistory(id, outcome string, limit int, cursor string) (state.HistoryPage, error) {
	f.record("history", id)
	f.historyOutcome = outcome
	f.historyLimit = limit
	f.historyCursor = cursor
	f.historyCalls = append(f.historyCalls, historyCall{id: id, outcome: outcome, limit: limit, cursor: cursor})
	if f.historyErr != nil {
		return state.HistoryPage{}, f.historyErr
	}
	if f.historyPages != nil {
		if page, ok := f.historyPages[id]; ok {
			if page.Items == nil {
				page.Items = []state.HistoryEntry{}
			}
			return page, nil
		}
	}
	if f.err != nil {
		return state.HistoryPage{}, f.err
	}
	return state.HistoryPage{Items: []state.HistoryEntry{}}, nil
}

func (f *fakeClient) Shutdown() error {
	f.record("stop", "")
	return f.err
}

func runCLI(t *testing.T, c jobClient, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut, c)
	return code, out.String(), errOut.String()
}

func TestRunRejectsMissingArguments(t *testing.T) {
	tests := []struct {
		command string
		usage   string
	}{
		{"add", "usage: sftpsync add <config-file>"},
		{"remove", "usage: sftpsync remove <id>"},
		{"rm", "usage: sftpsync remove <id>"},
		{"sync", "usage: sftpsync sync <id>"},
		{"pause", "usage: sftpsync pause <id>"},
		{"resume", "usage: sftpsync resume <id>"},
		{"reload", "usage: sftpsync reload <id>"},
	}

	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			c := &fakeClient{}
			code, stdout, stderr := runCLI(t, c, tt.command)

			if code != exitUsage {
				t.Fatalf("exit code = %d, want %d", code, exitUsage)
			}
			if !strings.Contains(stderr, tt.usage) {
				t.Fatalf("stderr = %q, want %q", stderr, tt.usage)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want no output", stdout)
			}
			if len(c.calls) != 0 {
				t.Fatalf("client was called with %v", c.calls)
			}
		})
	}
}

func TestRunRejectsUnknownCommandAndNoArguments(t *testing.T) {
	c := &fakeClient{}

	code, _, stderr := runCLI(t, c, "frobnicate")
	if code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr, "unknown command: frobnicate") || !strings.Contains(stderr, "usage: sftpsync") {
		t.Fatalf("stderr = %q", stderr)
	}

	code, _, stderr = runCLI(t, c)
	if code != exitUsage {
		t.Fatalf("exit code with no arguments = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr, "usage: sftpsync") {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestRunControlCommands(t *testing.T) {
	for _, command := range []string{"sync", "pause", "resume"} {
		t.Run(command, func(t *testing.T) {
			c := &fakeClient{}
			code, stdout, stderr := runCLI(t, c, command, "abc12345")

			if code != exitOK {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
			}
			want := command + " requested for job abc12345\n"
			if stdout != want {
				t.Fatalf("stdout = %q, want %q", stdout, want)
			}
			if len(c.calls) != 1 || c.calls[0] != command || c.lastID != "abc12345" {
				t.Fatalf("calls = %v, last ID = %q", c.calls, c.lastID)
			}
		})
	}
}

func TestRunReloadCommand(t *testing.T) {
	c := &fakeClient{}
	code, stdout, stderr := runCLI(t, c, "reload", "abc12345")

	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	if stdout != "reloaded job abc12345\n" {
		t.Fatalf("stdout = %q, want %q", stdout, "reloaded job abc12345\n")
	}
	if len(c.calls) != 1 || c.calls[0] != "reload" || c.lastID != "abc12345" {
		t.Fatalf("calls = %v, last ID = %q", c.calls, c.lastID)
	}
}

func TestRunReloadFailure(t *testing.T) {
	c := &fakeClient{err: errors.New("invalid config: sftp.host is required")}
	code, stdout, stderr := runCLI(t, c, "reload", "abc12345")

	if code != exitFailure {
		t.Fatalf("exit code = %d, want %d", code, exitFailure)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want no output", stdout)
	}
	if !strings.Contains(stderr, "invalid config") {
		t.Fatalf("stderr = %q, want the config error", stderr)
	}
}

func TestRunControlUnknownJob(t *testing.T) {
	for _, command := range []string{"sync", "pause", "resume"} {
		t.Run(command, func(t *testing.T) {
			c := &fakeClient{err: errors.New("job nope1234 not found")}
			code, stdout, stderr := runCLI(t, c, command, "nope1234")

			if code != exitFailure {
				t.Fatalf("exit code = %d, want %d", code, exitFailure)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want no output", stdout)
			}
			if !strings.Contains(stderr, "job nope1234 not found") {
				t.Fatalf("stderr = %q, want an actionable message", stderr)
			}
		})
	}
}

func TestRunStatusUnknownJob(t *testing.T) {
	c := &fakeClient{jobs: []daemon.JobResponse{{ID: "aaaaaaaa"}}}
	code, _, stderr := runCLI(t, c, "status", "nope1234")

	if code != exitFailure {
		t.Fatalf("exit code = %d, want %d", code, exitFailure)
	}
	if !strings.Contains(stderr, "job nope1234 not found") {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestRunListAndStatusReportUnreachableDaemon(t *testing.T) {
	for _, args := range [][]string{{"list"}, {"ls"}, {"status"}, {"status", "abc12345"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			c := &fakeClient{err: &apiclient.UnreachableError{Err: errors.New("dial unix: connection refused")}}
			code, _, stderr := runCLI(t, c, args...)

			if code != exitFailure {
				t.Fatalf("exit code = %d, want %d", code, exitFailure)
			}
			if !strings.Contains(stderr, "cannot reach daemon (is it running?)") || !strings.Contains(stderr, "connection refused") {
				t.Fatalf("stderr = %q, want the daemon hint and the cause", stderr)
			}
		})
	}
}

func TestRunControlReportsUnreachableDaemon(t *testing.T) {
	c := &fakeClient{err: &apiclient.UnreachableError{Err: errors.New("dial unix: connection refused")}}
	code, _, stderr := runCLI(t, c, "pause", "abc12345")

	if code != exitFailure {
		t.Fatalf("exit code = %d, want %d", code, exitFailure)
	}
	if !strings.Contains(stderr, "cannot reach daemon (is it running?)") {
		t.Fatalf("stderr = %q, want the daemon hint", stderr)
	}
}

func TestFailureMessageKeepsDaemonErrorsVerbatim(t *testing.T) {
	if got := failureMessage(errors.New("job abc12345 not found")); got != "job abc12345 not found" {
		t.Fatalf("failureMessage = %q, want the original error", got)
	}
}

func TestRunListEmpty(t *testing.T) {
	code, stdout, stderr := runCLI(t, &fakeClient{}, "list")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	if stdout != "no jobs\n" {
		t.Fatalf("stdout = %q, want %q", stdout, "no jobs\n")
	}
}

func TestRunListShowsJobNamesWithFallback(t *testing.T) {
	jobs := []daemon.JobResponse{
		{ID: "aaaaaaaa", Name: "Sony A7IV", ConfigPath: "/tmp/a.yaml", Status: daemon.StatusResponse{Phase: "idle"}},
		{ID: "bbbbbbbb", ConfigPath: "/home/me/photos.yaml", Status: daemon.StatusResponse{Phase: "paused", Paused: true}},
		{ID: "cccccccc", Status: daemon.StatusResponse{Phase: "idle"}},
	}

	code, stdout, stderr := runCLI(t, &fakeClient{jobs: jobs}, "list")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	for _, want := range []string{"NAME", "aaaaaaaa", "Sony A7IV", "bbbbbbbb", "photos", "cccccccc"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout missing %q:\n%s", want, stdout)
		}
	}
}

func TestRunStatusShowsNameWhenSet(t *testing.T) {
	job := daemon.JobResponse{
		ID:         "abc12345",
		Name:       "Sony A7IV",
		ConfigPath: "/tmp/a.yaml",
		Status:     daemon.StatusResponse{Phase: "idle"},
	}

	code, stdout, stderr := runCLI(t, &fakeClient{jobs: []daemon.JobResponse{job}}, "status", "abc12345")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	if !strings.Contains(stdout, "name:          Sony A7IV") {
		t.Fatalf("stdout missing name line:\n%s", stdout)
	}
}

func TestRunStatusOmitsNameWhenUnset(t *testing.T) {
	job := daemon.JobResponse{
		ID:         "abc12345",
		ConfigPath: "/tmp/a.yaml",
		Status:     daemon.StatusResponse{Phase: "idle"},
	}

	_, stdout, _ := runCLI(t, &fakeClient{jobs: []daemon.JobResponse{job}}, "status", "abc12345")
	if strings.Contains(stdout, "name:") {
		t.Fatalf("stdout should omit name line:\n%s", stdout)
	}
}

func TestRunStatusDetailWithNoBatchYet(t *testing.T) {
	job := daemon.JobResponse{
		ID:         "abc12345",
		ConfigPath: "/tmp/a.yaml",
		Status:     daemon.StatusResponse{Phase: "idle"},
	}

	code, stdout, stderr := runCLI(t, &fakeClient{jobs: []daemon.JobResponse{job}}, "status", "abc12345")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}

	// A job that has never run a batch must still render cleanly.
	for _, want := range []string{
		"phase:         idle",
		"paused:        no",
		"last sync:     never",
		"last success:  never",
		"batch:         -",
		"bytes:         -",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout missing %q:\n%s", want, stdout)
		}
	}
	for _, unwanted := range []string{"0 of 0", "current file", "error:"} {
		if strings.Contains(stdout, unwanted) {
			t.Fatalf("stdout should not contain %q:\n%s", unwanted, stdout)
		}
	}
}

func TestRunStatusShowsPausedAndErrorRows(t *testing.T) {
	job := daemon.JobResponse{
		ID: "abc12345",
		Status: daemon.StatusResponse{
			Phase:          "downloading",
			Paused:         true,
			BatchTotal:     4,
			Completed:      1,
			Failed:         1,
			Remaining:      2,
			BytesTotal:     2048,
			BytesCompleted: 1024,
			LastError:      "copy failed",
		},
	}

	_, stdout, _ := runCLI(t, &fakeClient{jobs: []daemon.JobResponse{job}}, "status", "abc12345")

	for _, want := range []string{
		"phase:         downloading (paused)",
		"paused:        yes",
		"batch:         1/4 complete, 1 failed, 2 remaining",
		"bytes:         1.0 KB of 2.0 KB (50%)",
		"error:         copy failed",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout missing %q:\n%s", want, stdout)
		}
	}
}

func TestRunStatusWithoutIDPrintsEveryJob(t *testing.T) {
	jobs := []daemon.JobResponse{
		{ID: "aaaaaaaa", Status: daemon.StatusResponse{Phase: "idle"}},
		{ID: "bbbbbbbb", Status: daemon.StatusResponse{Phase: "paused", Paused: true}},
	}

	code, stdout, stderr := runCLI(t, &fakeClient{jobs: jobs}, "status")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	for _, id := range []string{"aaaaaaaa", "bbbbbbbb"} {
		if !strings.Contains(stdout, "id:            "+id) {
			t.Fatalf("stdout missing job %s:\n%s", id, stdout)
		}
	}
	if !strings.Contains(stdout, "paused:        yes") {
		t.Fatalf("stdout missing the paused state:\n%s", stdout)
	}
}

func TestRunRemoveReportsID(t *testing.T) {
	c := &fakeClient{}
	code, stdout, stderr := runCLI(t, c, "rm", "abc12345")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	if stdout != "removed job abc12345\n" {
		t.Fatalf("stdout = %q", stdout)
	}
	if len(c.calls) != 1 || c.calls[0] != "remove" {
		t.Fatalf("calls = %v", c.calls)
	}
}

func TestRunVersionDoesNotContactDaemon(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"--version"}, {"-version"}, {"-v"}} {
		t.Run(args[0], func(t *testing.T) {
			c := &fakeClient{err: errors.New("daemon must not be contacted")}
			code, stdout, stderr := runCLI(t, c, args...)

			if code != exitOK {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
			}
			if stdout != version+"\n" {
				t.Fatalf("stdout = %q, want %q", stdout, version+"\n")
			}
			if stderr != "" {
				t.Fatalf("stderr = %q, want no output", stderr)
			}
			if len(c.calls) != 0 {
				t.Fatalf("client was called with %v", c.calls)
			}
		})
	}
}

func TestUsageListsVersionCommand(t *testing.T) {
	if !strings.Contains(usageText, "  version") {
		t.Fatalf("usageText does not list the version command:\n%s", usageText)
	}
}

func withSelfmanageEnv(t *testing.T, env selfmanage.Env) {
	t.Helper()
	old := selfmanageEnvForCLI
	selfmanageEnvForCLI = func() selfmanage.Env { return env }
	t.Cleanup(func() { selfmanageEnvForCLI = old })
}

func TestUsageListsLifecycleCommands(t *testing.T) {
	for _, want := range []string{"  upgrade", "  uninstall", "  version"} {
		if !strings.Contains(usageText, want) {
			t.Fatalf("usageText missing %q:\n%s", want, usageText)
		}
	}
}

func TestRunLifecycleCommandsRejectInvalidFlags(t *testing.T) {
	for _, command := range []string{"upgrade", "uninstall"} {
		t.Run(command, func(t *testing.T) {
			c := &fakeClient{}
			code, stdout, stderr := runCLI(t, c, command, "--bogus")
			if code != exitUsage {
				t.Fatalf("exit code = %d, want %d", code, exitUsage)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want no output", stdout)
			}
			if !strings.Contains(stderr, "usage: sftpsync "+command) {
				t.Fatalf("stderr = %q, want usage line", stderr)
			}
			if len(c.calls) != 0 {
				t.Fatalf("client was called with %v", c.calls)
			}
		})
	}
}

func TestRunLifecycleCommandsRejectExtraArguments(t *testing.T) {
	for _, command := range []string{"upgrade", "uninstall"} {
		t.Run(command, func(t *testing.T) {
			c := &fakeClient{}
			code, _, stderr := runCLI(t, c, command, "extra")
			if code != exitUsage {
				t.Fatalf("exit code = %d, want %d", code, exitUsage)
			}
			if !strings.Contains(stderr, "unexpected argument") {
				t.Fatalf("stderr = %q", stderr)
			}
		})
	}
}

func TestRunUpgradeCheckDispatches(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/r1chjames/sftp-sync/releases/latest" {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"tag_name":"v9.9.9"}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	oldVersion := version
	version = "v0.1.0"
	t.Cleanup(func() { version = oldVersion })

	home := t.TempDir()
	withSelfmanageEnv(t, selfmanage.Env{
		OS:              "linux",
		Arch:            "amd64",
		HomeDir:         home,
		BinDir:          filepath.Join(home, "bin"),
		APIBaseURL:      srv.URL,
		DownloadBaseURL: srv.URL,
		HTTPClient:      srv.Client(),
		Runner:          func(string, ...string) error { return nil },
		Stdin:           strings.NewReader(""),
	})

	c := &fakeClient{}
	code, stdout, stderr := runCLI(t, c, "upgrade", "--check")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	for _, want := range []string{
		"current version: v0.1.0",
		"target version:  v9.9.9",
		"update available: yes",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout missing %q:\n%s", want, stdout)
		}
	}
	if len(c.calls) != 0 {
		t.Fatalf("client was called with %v", c.calls)
	}
}

func TestRunUpgradeVersionUsesTagEndpoint(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"tag_name":"v0.2.0"}`)
	}))
	defer srv.Close()

	oldVersion := version
	version = "v0.1.0"
	t.Cleanup(func() { version = oldVersion })

	home := t.TempDir()
	withSelfmanageEnv(t, selfmanage.Env{
		OS:              "linux",
		Arch:            "amd64",
		HomeDir:         home,
		BinDir:          filepath.Join(home, "bin"),
		APIBaseURL:      srv.URL,
		DownloadBaseURL: srv.URL,
		HTTPClient:      srv.Client(),
		Runner:          func(string, ...string) error { return nil },
		Stdin:           strings.NewReader(""),
	})

	code, stdout, stderr := runCLI(t, &fakeClient{}, "upgrade", "--check", "--version", "v0.2.0")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	if gotPath != "/repos/r1chjames/sftp-sync/releases/tags/v0.2.0" {
		t.Fatalf("request path = %q, want tag endpoint", gotPath)
	}
	if !strings.Contains(stdout, "update available: yes") {
		t.Fatalf("stdout missing verdict:\n%s", stdout)
	}
}

func TestRunUninstallStopsDaemonAndPreservesData(t *testing.T) {
	home := t.TempDir()
	binDir := filepath.Join(home, "bin")
	writeTestFile(t, filepath.Join(binDir, "sftpsync"), "sync")
	writeTestFile(t, filepath.Join(binDir, "sftpsyncd"), "daemon")
	dataDir := filepath.Join(home, ".local", "share", "sftpsync")
	configDir := filepath.Join(home, ".config", "sftpsync")
	writeTestFile(t, filepath.Join(dataDir, "registry.json"), "{}")
	writeTestFile(t, filepath.Join(configDir, "config.yaml"), "x")
	writeTestFile(t, filepath.Join(home, ".config", "systemd", "user", "sftpsyncd.service"), "[Unit]")

	withSelfmanageEnv(t, selfmanage.Env{
		OS:      "linux",
		Arch:    "amd64",
		HomeDir: home,
		BinDir:  binDir,
		Runner:  func(string, ...string) error { return nil },
		Stdin:   strings.NewReader(""),
	})

	c := &fakeClient{}
	code, stdout, stderr := runCLI(t, c, "uninstall")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	if len(c.calls) != 1 || c.calls[0] != "stop" {
		t.Fatalf("client calls = %v, want graceful shutdown", c.calls)
	}
	if _, err := os.Stat(filepath.Join(binDir, "sftpsync")); !os.IsNotExist(err) {
		t.Fatalf("sftpsync still exists, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "registry.json")); err != nil {
		t.Fatalf("data should be preserved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(configDir, "config.yaml")); err != nil {
		t.Fatalf("config should be preserved: %v", err)
	}
	if !strings.Contains(stdout, "preserved") {
		t.Fatalf("stdout missing preservation note:\n%s", stdout)
	}
}

func TestRunUninstallPurgeConfirmation(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		input    string
		wantCode int
		wantGone bool
	}{
		{
			name:     "declined",
			args:     []string{"uninstall", "--purge"},
			input:    "no\n",
			wantCode: exitFailure,
			wantGone: false,
		},
		{
			name:     "EOF",
			args:     []string{"uninstall", "--purge"},
			input:    "",
			wantCode: exitFailure,
			wantGone: false,
		},
		{
			name:     "confirmed",
			args:     []string{"uninstall", "--purge"},
			input:    "yes\n",
			wantCode: exitOK,
			wantGone: true,
		},
		{
			name:     "--yes skips prompt",
			args:     []string{"uninstall", "--purge", "--yes"},
			input:    "no\n",
			wantCode: exitOK,
			wantGone: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			binDir := filepath.Join(home, "bin")
			writeTestFile(t, filepath.Join(binDir, "sftpsync"), "sync")
			dataDir := filepath.Join(home, ".local", "share", "sftpsync")
			configDir := filepath.Join(home, ".config", "sftpsync")
			writeTestFile(t, filepath.Join(dataDir, "registry.json"), "{}")
			writeTestFile(t, filepath.Join(configDir, "config.yaml"), "x")

			withSelfmanageEnv(t, selfmanage.Env{
				OS:      "linux",
				Arch:    "amd64",
				HomeDir: home,
				BinDir:  binDir,
				Runner:  func(string, ...string) error { return nil },
				Stdin:   strings.NewReader(tt.input),
			})

			code, _, stderr := runCLI(t, &fakeClient{}, tt.args...)
			if code != tt.wantCode {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, tt.wantCode, stderr)
			}
			_, dataErr := os.Stat(dataDir)
			_, configErr := os.Stat(configDir)
			if tt.wantGone {
				if !os.IsNotExist(dataErr) || !os.IsNotExist(configErr) {
					t.Fatalf("data/config still exist (dataErr=%v configErr=%v)", dataErr, configErr)
				}
			} else {
				if dataErr != nil || configErr != nil {
					t.Fatalf("data/config removed on cancelled purge (dataErr=%v configErr=%v)", dataErr, configErr)
				}
			}
		})
	}
}

// withLogPath points the logs command at path and restores the default on
// return.
func withLogPath(t *testing.T, path string) {
	t.Helper()
	old := logPathForCLI
	logPathForCLI = func() string { return path }
	t.Cleanup(func() { logPathForCLI = old })
}

func writeLogLines(t *testing.T, n int) string {
	t.Helper()
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	path := filepath.Join(t.TempDir(), "sftpsyncd.log")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunLogsDefaultsToLast100Lines(t *testing.T) {
	withLogPath(t, writeLogLines(t, 150))

	code, stdout, stderr := runCLI(t, &fakeClient{}, "logs")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	got := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if len(got) != 100 {
		t.Fatalf("stdout has %d lines, want 100", len(got))
	}
	if got[0] != "line 51" || got[len(got)-1] != "line 150" {
		t.Fatalf("stdout = %q ... %q, want line 51 ... line 150", got[0], got[len(got)-1])
	}
}

func TestRunLogsLinesFlag(t *testing.T) {
	withLogPath(t, writeLogLines(t, 10))

	for _, args := range [][]string{{"logs", "--lines", "3"}, {"logs", "--lines=3"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, stdout, stderr := runCLI(t, &fakeClient{}, args...)
			if code != exitOK {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
			}
			if stdout != "line 8\nline 9\nline 10\n" {
				t.Fatalf("stdout = %q", stdout)
			}
		})
	}
}

func TestRunLogsLinesFlagAfterJobID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sftpsyncd.log")
	content := `{"job_id":"abc12345"}
job_id=abc12345 started
job abc12345 finished
{"job_id":"other"}
job_id=other started
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	withLogPath(t, path)

	code, stdout, stderr := runCLI(t, &fakeClient{}, "logs", "other", "--lines", "1")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	if stdout != "job_id=other started\n" {
		t.Fatalf("stdout = %q", stdout)
	}
}

func TestRunLogsFiltersByJobID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sftpsyncd.log")
	content := `{"job_id":"abc"}
job_id=abc started
job abc finished
{"job_id":"other"}
job_id=abc123 started
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	withLogPath(t, path)

	code, stdout, stderr := runCLI(t, &fakeClient{}, "logs", "abc")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	want := "{\"job_id\":\"abc\"}\njob_id=abc started\njob abc finished\n"
	if stdout != want {
		t.Fatalf("stdout = %q, want %q", stdout, want)
	}
}

func TestRunLogsMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.log")
	withLogPath(t, path)

	code, stdout, stderr := runCLI(t, &fakeClient{}, "logs")
	if code != exitFailure {
		t.Fatalf("exit code = %d, want %d", code, exitFailure)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want no output", stdout)
	}
	if !strings.Contains(stderr, "log file not found") || !strings.Contains(stderr, path) {
		t.Fatalf("stderr = %q, want the missing path", stderr)
	}
}

func TestRunLogsRejectsInvalidArguments(t *testing.T) {
	withLogPath(t, writeLogLines(t, 3))

	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "zero lines", args: []string{"logs", "--lines", "0"}, want: "--lines must be >= 1"},
		{name: "negative lines", args: []string{"logs", "--lines=-2"}, want: "--lines must be >= 1"},
		{name: "unknown flag", args: []string{"logs", "--bogus"}, want: "usage: sftpsync logs"},
		{name: "unknown flag after id", args: []string{"logs", "abc12345", "--bogus"}, want: "usage: sftpsync logs"},
		{name: "extra positional", args: []string{"logs", "abc12345", "extra"}, want: "unexpected argument: extra"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := runCLI(t, &fakeClient{}, tt.args...)
			if code != exitUsage {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitUsage, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want no output", stdout)
			}
			if !strings.Contains(stderr, tt.want) {
				t.Fatalf("stderr = %q, want %q", stderr, tt.want)
			}
		})
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestRunListJSONEmpty(t *testing.T) {
	code, stdout, stderr := runCLI(t, &fakeClient{}, "list", "--json")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	if stderr != "" {
		t.Fatalf("stderr = %q, want no output", stderr)
	}
	if strings.TrimSpace(stdout) != "[]" {
		t.Fatalf("stdout = %q, want []", stdout)
	}
}

func TestRunListJSONPopulated(t *testing.T) {
	jobs := []daemon.JobResponse{{
		ID:         "aaaaaaaa",
		Name:       "Sony A7IV",
		ConfigPath: "/tmp/a.yaml",
		Status:     daemon.StatusResponse{Phase: "idle"},
	}}

	code, stdout, stderr := runCLI(t, &fakeClient{jobs: jobs}, "list", "--json")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	if stderr != "" {
		t.Fatalf("stderr = %q, want no output", stderr)
	}

	var got []daemon.JobResponse
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("unmarshal stdout: %v\nstdout = %q", err, stdout)
	}
	if len(got) != 1 {
		t.Fatalf("got %d jobs, want 1", len(got))
	}
	if got[0].ID != "aaaaaaaa" || got[0].Name != "Sony A7IV" || got[0].ConfigPath != "/tmp/a.yaml" || got[0].Status.Phase != "idle" {
		t.Fatalf("job = %+v, want ID/Name/ConfigPath/Phase to match", got[0])
	}
}

func TestRunStatusJSONEmpty(t *testing.T) {
	code, stdout, stderr := runCLI(t, &fakeClient{}, "status", "--json")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	if strings.TrimSpace(stdout) != "[]" {
		t.Fatalf("stdout = %q, want []", stdout)
	}
}

func TestRunStatusJSONAll(t *testing.T) {
	jobs := []daemon.JobResponse{
		{ID: "aaaaaaaa", Status: daemon.StatusResponse{Phase: "idle"}},
		{ID: "bbbbbbbb", Status: daemon.StatusResponse{Phase: "paused"}},
	}

	code, stdout, stderr := runCLI(t, &fakeClient{jobs: jobs}, "status", "--json")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}

	var got []daemon.JobResponse
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("unmarshal stdout: %v\nstdout = %q", err, stdout)
	}
	if len(got) != 2 {
		t.Fatalf("got %d jobs, want 2", len(got))
	}
	if got[0].ID != "aaaaaaaa" || got[1].ID != "bbbbbbbb" {
		t.Fatalf("job IDs = %q, %q, want aaaaaaaa, bbbbbbbb in order", got[0].ID, got[1].ID)
	}
}

func TestRunStatusJSONSingleBeforeAndAfter(t *testing.T) {
	jobs := []daemon.JobResponse{{
		ID:     "abc12345",
		Status: daemon.StatusResponse{Phase: "idle"},
	}}

	for _, args := range [][]string{
		{"status", "--json", "abc12345"},
		{"status", "abc12345", "--json"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, stdout, stderr := runCLI(t, &fakeClient{jobs: jobs}, args...)
			if code != exitOK {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
			}
			if stderr != "" {
				t.Fatalf("stderr = %q, want no output", stderr)
			}

			var got daemon.JobResponse
			if err := json.Unmarshal([]byte(stdout), &got); err != nil {
				t.Fatalf("unmarshal stdout: %v\nstdout = %q", err, stdout)
			}
			if got.ID != "abc12345" || got.Status.Phase != "idle" {
				t.Fatalf("job = %+v, want ID abc12345 and phase idle", got)
			}
		})
	}
}

func TestRunStatusJSONUnknownJob(t *testing.T) {
	c := &fakeClient{jobs: []daemon.JobResponse{{ID: "aaaaaaaa"}}}
	code, stdout, stderr := runCLI(t, c, "status", "--json", "nope1234")

	if code != exitFailure {
		t.Fatalf("exit code = %d, want %d", code, exitFailure)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want no output", stdout)
	}
	if !strings.Contains(stderr, "job nope1234 not found") {
		t.Fatalf("stderr = %q, want an actionable message", stderr)
	}
}

func TestRunVersionJSON(t *testing.T) {
	old := version
	version = "v9.8.7"
	t.Cleanup(func() { version = old })

	c := &fakeClient{err: errors.New("daemon must not be contacted")}
	code, stdout, stderr := runCLI(t, c, "version", "--json")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	if stderr != "" {
		t.Fatalf("stderr = %q, want no output", stderr)
	}
	if len(c.calls) != 0 {
		t.Fatalf("client was called with %v", c.calls)
	}

	var got struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("unmarshal stdout: %v\nstdout = %q", err, stdout)
	}
	if got.Version != "v9.8.7" {
		t.Fatalf("version = %q, want v9.8.7", got.Version)
	}
}

func TestRunListAndStatusRejectBadArgs(t *testing.T) {
	for _, args := range [][]string{{"list", "--bogus"}, {"status", "--bogus"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			c := &fakeClient{}
			code, stdout, stderr := runCLI(t, c, args...)

			if code != exitUsage {
				t.Fatalf("exit code = %d, want %d", code, exitUsage)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want no output", stdout)
			}
			if !strings.Contains(stderr, "usage: sftpsync ") {
				t.Fatalf("stderr = %q, want a usage line", stderr)
			}
			if len(c.calls) != 0 {
				t.Fatalf("client was called with %v", c.calls)
			}
		})
	}
}

func TestUsageListsDoctorAndJSON(t *testing.T) {
	for _, want := range []string{"  doctor", "list [--json]", "status [<id>] [--json]", "version [--json]"} {
		if !strings.Contains(usageText, want) {
			t.Fatalf("usageText missing %q:\n%s", want, usageText)
		}
	}
}

func TestRunHistorySingleJob(t *testing.T) {
	t1 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	t2 := time.Date(2026, 1, 2, 2, 4, 5, 0, time.UTC)
	c := &fakeClient{historyPages: map[string]state.HistoryPage{
		"abc12345": {Items: []state.HistoryEntry{
			{Time: t1, Path: "/photos/IMG_0001.ARW", Outcome: state.OutcomeImported, Bytes: 2048, Detail: "ok"},
			{Time: t2, Path: "/photos/IMG_0002.ARW", Outcome: state.OutcomeFailed, Error: "permission denied"},
		}},
	}}

	code, stdout, stderr := runCLI(t, c, "history", "abc12345")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	for _, want := range []string{
		"2026-01-02 03:04:05",
		"2026-01-02 02:04:05",
		"/photos/IMG_0001.ARW",
		"imported",
		"/photos/IMG_0002.ARW",
		"failed",
		"permission denied",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "{") {
		t.Fatalf("stdout should not be JSON:\n%s", stdout)
	}
	if len(c.calls) != 1 || c.calls[0] != "history" {
		t.Fatalf("calls = %v, want only [history]", c.calls)
	}
	if c.lastID != "abc12345" {
		t.Fatalf("history id = %q, want abc12345", c.lastID)
	}
	if c.historyLimit != 100 {
		t.Fatalf("history limit = %d, want 100", c.historyLimit)
	}
	if c.historyCursor != "" {
		t.Fatalf("history cursor = %q, want empty", c.historyCursor)
	}
}

func TestRunHistoryAllJobs(t *testing.T) {
	jobs := []daemon.JobResponse{
		{ID: "aaaaaaaa", Name: "Sony A7IV", ConfigPath: "/tmp/a.yaml"},
		{ID: "bbbbbbbb", ConfigPath: "/tmp/photos.yaml"},
	}
	newest := time.Date(2026, 1, 3, 12, 0, 0, 0, time.UTC)
	middle := time.Date(2026, 1, 3, 11, 0, 0, 0, time.UTC)
	oldest := time.Date(2026, 1, 3, 10, 0, 0, 0, time.UTC)
	c := &fakeClient{
		jobs: jobs,
		historyPages: map[string]state.HistoryPage{
			"aaaaaaaa": {Items: []state.HistoryEntry{
				{Time: oldest, Path: "/a/old.ARW", Outcome: state.OutcomeImported},
				{Time: newest, Path: "/a/new.ARW", Outcome: state.OutcomeImported},
			}},
			"bbbbbbbb": {Items: []state.HistoryEntry{
				{Time: middle, Path: "/b/mid.ARW", Outcome: state.OutcomeRenamed},
			}},
		},
	}

	code, stdout, stderr := runCLI(t, c, "history")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	for _, want := range []string{"Sony A7IV", "aaaaaaaa", "photos", "bbbbbbbb"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout missing %q:\n%s", want, stdout)
		}
	}
	newIdx := strings.Index(stdout, "/a/new.ARW")
	midIdx := strings.Index(stdout, "/b/mid.ARW")
	oldIdx := strings.Index(stdout, "/a/old.ARW")
	if newIdx < 0 || midIdx < 0 || oldIdx < 0 {
		t.Fatalf("stdout missing entries:\n%s", stdout)
	}
	if !(newIdx < midIdx && midIdx < oldIdx) {
		t.Fatalf("entries not newest-first: new=%d mid=%d old=%d\n%s", newIdx, midIdx, oldIdx, stdout)
	}
	if len(c.calls) != 3 || c.calls[0] != "list" || c.calls[1] != "history" || c.calls[2] != "history" {
		t.Fatalf("calls = %v, want list then history for each job", c.calls)
	}
}

func TestRunHistoryOutcomeFlag(t *testing.T) {
	for _, args := range [][]string{
		{"history", "abc12345", "--outcome", "renamed"},
		{"history", "--outcome", "renamed", "abc12345"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			c := &fakeClient{}
			code, _, stderr := runCLI(t, c, args...)
			if code != exitOK {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
			}
			if c.historyOutcome != "renamed" {
				t.Fatalf("history outcome = %q, want renamed", c.historyOutcome)
			}
		})
	}
}

func TestRunHistoryLimitAllJobs(t *testing.T) {
	jobs := []daemon.JobResponse{
		{ID: "aaaaaaaa", Name: "Sony A7IV", ConfigPath: "/tmp/a.yaml"},
		{ID: "bbbbbbbb", ConfigPath: "/tmp/photos.yaml"},
	}
	t1 := time.Date(2026, 1, 3, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 1, 3, 11, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 1, 3, 10, 0, 0, 0, time.UTC)
	c := &fakeClient{
		jobs: jobs,
		historyPages: map[string]state.HistoryPage{
			"aaaaaaaa": {Items: []state.HistoryEntry{
				{Time: t1, Path: "/a/newest.ARW", Outcome: state.OutcomeImported},
				{Time: t3, Path: "/a/oldest.ARW", Outcome: state.OutcomeImported},
			}},
			"bbbbbbbb": {Items: []state.HistoryEntry{
				{Time: t2, Path: "/b/middle.ARW", Outcome: state.OutcomeImported},
			}},
		},
	}

	code, stdout, stderr := runCLI(t, c, "history", "--limit", "2")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
	}
	if !strings.Contains(stdout, "/a/newest.ARW") || !strings.Contains(stdout, "/b/middle.ARW") {
		t.Fatalf("stdout missing newest two entries:\n%s", stdout)
	}
	if strings.Contains(stdout, "/a/oldest.ARW") {
		t.Fatalf("stdout should drop the oldest entry:\n%s", stdout)
	}
	if len(c.historyCalls) != 2 {
		t.Fatalf("history calls = %d, want 2", len(c.historyCalls))
	}
	for _, hc := range c.historyCalls {
		if hc.limit != 2 {
			t.Fatalf("history call %+v limit = %d, want 2", hc, hc.limit)
		}
	}
}

func TestRunHistoryRejectsInvalidLimit(t *testing.T) {
	for _, args := range [][]string{
		{"history", "abc12345", "--limit", "0"},
		{"history", "abc12345", "--limit=-1"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			c := &fakeClient{}
			code, stdout, stderr := runCLI(t, c, args...)
			if code != exitUsage {
				t.Fatalf("exit code = %d, want %d", code, exitUsage)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want no output", stdout)
			}
			if !strings.Contains(stderr, "--limit must be >= 1") {
				t.Fatalf("stderr = %q, want --limit hint", stderr)
			}
			if len(c.calls) != 0 {
				t.Fatalf("client was called with %v", c.calls)
			}
		})
	}
}

func TestRunHistoryJSON(t *testing.T) {
	t1 := time.Date(2026, 1, 3, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 1, 3, 11, 0, 0, 0, time.UTC)
	entriesA := []state.HistoryEntry{
		{Time: t1, Path: "/a/one.ARW", Outcome: state.OutcomeImported, Bytes: 1234, Detail: "imported"},
	}
	entriesB := []state.HistoryEntry{
		{Time: t2, Path: "/b/two.ARW", Outcome: state.OutcomeFailed, Bytes: 0, Error: "permission denied"},
	}

	t.Run("single job", func(t *testing.T) {
		c := &fakeClient{historyPages: map[string]state.HistoryPage{"abc12345": {Items: entriesA}}}
		code, stdout, stderr := runCLI(t, c, "history", "abc12345", "--json")
		if code != exitOK {
			t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
		}
		var got []historyRecord
		if err := json.Unmarshal([]byte(stdout), &got); err != nil {
			t.Fatalf("unmarshal stdout: %v\nstdout = %q", err, stdout)
		}
		if len(got) != 1 {
			t.Fatalf("got %d records, want 1", len(got))
		}
		r := got[0]
		if r.JobID != "abc12345" || !r.Time.Equal(t1) || r.Path != "/a/one.ARW" || r.Outcome != state.OutcomeImported || r.Bytes != 1234 || r.Detail != "imported" || r.Error != "" {
			t.Fatalf("record = %+v, want fields to match", r)
		}
	})

	t.Run("all jobs", func(t *testing.T) {
		c := &fakeClient{
			jobs: []daemon.JobResponse{
				{ID: "aaaaaaaa", Name: "Sony A7IV", ConfigPath: "/tmp/a.yaml"},
				{ID: "bbbbbbbb", ConfigPath: "/tmp/photos.yaml"},
			},
			historyPages: map[string]state.HistoryPage{
				"aaaaaaaa": {Items: entriesA},
				"bbbbbbbb": {Items: entriesB},
			},
		}
		code, stdout, stderr := runCLI(t, c, "history", "--json")
		if code != exitOK {
			t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
		}
		var got []historyRecord
		if err := json.Unmarshal([]byte(stdout), &got); err != nil {
			t.Fatalf("unmarshal stdout: %v\nstdout = %q", err, stdout)
		}
		if len(got) != 2 {
			t.Fatalf("got %d records, want 2", len(got))
		}
		if got[0].JobID != "aaaaaaaa" || got[0].JobName != "Sony A7IV" || got[0].Path != "/a/one.ARW" || got[0].Outcome != state.OutcomeImported || got[0].Bytes != 1234 || got[0].Detail != "imported" {
			t.Fatalf("record[0] = %+v, want fields to match", got[0])
		}
		if got[1].JobID != "bbbbbbbb" || got[1].JobName != "photos" || !got[1].Time.Equal(t2) || got[1].Path != "/b/two.ARW" || got[1].Outcome != state.OutcomeFailed || got[1].Bytes != 0 || got[1].Error != "permission denied" {
			t.Fatalf("record[1] = %+v, want fields to match", got[1])
		}
	})

	t.Run("empty", func(t *testing.T) {
		code, stdout, stderr := runCLI(t, &fakeClient{}, "history", "abc12345", "--json")
		if code != exitOK {
			t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, stderr)
		}
		if strings.TrimSpace(stdout) != "[]" {
			t.Fatalf("stdout = %q, want []", stdout)
		}
	})
}

func TestRunHistoryRejectsInvalidArguments(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "unknown flag", args: []string{"history", "--bogus"}, want: "usage: sftpsync history"},
		{name: "unknown flag before id", args: []string{"history", "--bogus", "abc12345"}, want: "usage: sftpsync history"},
		{name: "unknown flag after id", args: []string{"history", "abc12345", "--bogus"}, want: "usage: sftpsync history"},
		{name: "extra positional", args: []string{"history", "abc12345", "extra"}, want: "unexpected argument: extra"},
		{name: "invalid outcome", args: []string{"history", "abc12345", "--outcome", "bogus"}, want: "invalid outcome: bogus"},
		{name: "non-integer limit", args: []string{"history", "abc12345", "--limit", "nope"}, want: "usage: sftpsync history"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &fakeClient{}
			code, stdout, stderr := runCLI(t, c, tt.args...)
			if code != exitUsage {
				t.Fatalf("exit code = %d, want %d", code, exitUsage)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want no output", stdout)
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

func TestRunHistoryReportsUnreachableDaemon(t *testing.T) {
	for _, args := range [][]string{{"history", "abc12345"}, {"history"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			c := &fakeClient{err: &apiclient.UnreachableError{Err: errors.New("dial unix: connection refused")}}
			code, _, stderr := runCLI(t, c, args...)
			if code != exitFailure {
				t.Fatalf("exit code = %d, want %d", code, exitFailure)
			}
			if !strings.Contains(stderr, "cannot reach daemon (is it running?)") || !strings.Contains(stderr, "connection refused") {
				t.Fatalf("stderr = %q, want the daemon hint and the cause", stderr)
			}
		})
	}
}

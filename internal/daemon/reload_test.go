package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r1chjames/sftp-sync/internal/config"
	"github.com/r1chjames/sftp-sync/internal/syncer"
)

func jobConfigYAML(name, localPath string) string {
	return fmt.Sprintf("name: %s\nsftp:\n  host: example.com\n  user: test\n  remote_path: /photos\nlocal_path: %s\nsync:\n  interval: 60s\n  workers: 1\n", name, localPath)
}

func writeJobConfig(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0644); err != nil {
		t.Fatal(err)
	}
}

func readRegistryEntry(t *testing.T, d *Daemon, id string) registryEntry {
	t.Helper()
	data, err := os.ReadFile(d.registryPath)
	if err != nil {
		t.Fatalf("read registry: %v", err)
	}
	reg, err := parseRegistry(data)
	if err != nil {
		t.Fatalf("parse registry: %v", err)
	}
	for _, entry := range reg.Jobs {
		if entry.ID == id {
			return entry
		}
	}
	t.Fatalf("registry has no entry for %s: %+v", id, reg.Jobs)
	return registryEntry{}
}

func TestReloadJobSwapsSyncerAndPreservesIdentity(t *testing.T) {
	dir := t.TempDir()
	localPath := filepath.Join(dir, "dest")
	configPath := filepath.Join(dir, "job.yaml")
	writeJobConfig(t, configPath, jobConfigYAML("Updated Name", localPath))

	old := &stubJobSyncer{status: syncer.SyncStatus{Phase: syncer.PhaseIdle}}
	added := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)
	job := &Job{
		ID:         "abc12345",
		Name:       "Old Name",
		ConfigPath: configPath,
		AddedAt:    added,
		LocalPath:  "/old/dest",
		syncer:     old,
	}
	d := newTestDaemon(t, job)
	newStub := &stubJobSyncer{status: syncer.SyncStatus{Phase: syncer.PhaseIdle}}
	var gotCfg *config.Config
	d.newSyncer = func(cfg *config.Config) jobSyncer {
		gotCfg = cfg
		return newStub
	}

	got, err := d.ReloadJob("abc12345")
	if err != nil {
		t.Fatalf("ReloadJob: %v", err)
	}
	if got.ID != "abc12345" || !got.AddedAt.Equal(added) || got.ConfigPath != configPath {
		t.Fatalf("job identity changed: %+v", got)
	}
	if got.Name != "Updated Name" || got.LocalPath != localPath {
		t.Fatalf("job config fields not updated: name=%q local=%q", got.Name, got.LocalPath)
	}
	if got.syncer != newStub {
		t.Fatal("job syncer was not swapped")
	}
	if len(old.actions) != 1 || old.actions[0] != "stop" {
		t.Fatalf("old syncer actions = %v, want one stop", old.actions)
	}
	if len(newStub.actions) != 1 || newStub.actions[0] != "start" {
		t.Fatalf("new syncer actions = %v, want one start", newStub.actions)
	}
	wantState := config.ExpandHome(dataDir + "/jobs/abc12345.json")
	if gotCfg.StatePath != wantState {
		t.Fatalf("state path = %q, want %q", gotCfg.StatePath, wantState)
	}
	if gotCfg.Name != "Updated Name" || gotCfg.LocalPath != localPath {
		t.Fatalf("reloaded config = %+v", gotCfg)
	}

	entry := readRegistryEntry(t, d, "abc12345")
	if entry.Name != "Updated Name" || entry.Paused || !entry.AddedAt.Equal(added) || entry.ConfigPath != configPath {
		t.Fatalf("registry entry = %+v", entry)
	}
}

func TestReloadJobKeepsPausedStateBeforeStart(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "job.yaml")
	writeJobConfig(t, configPath, jobConfigYAML("Paused Job", filepath.Join(dir, "dest")))

	old := &stubJobSyncer{status: syncer.SyncStatus{Phase: syncer.PhasePaused, Paused: true}}
	job := &Job{ID: "abc12345", ConfigPath: configPath, AddedAt: time.Now(), syncer: old}
	d := newTestDaemon(t, job)
	newStub := &stubJobSyncer{}
	d.newSyncer = func(*config.Config) jobSyncer { return newStub }

	if _, err := d.ReloadJob("abc12345"); err != nil {
		t.Fatalf("ReloadJob: %v", err)
	}
	if got := strings.Join(newStub.actions, ","); got != "pause,start" {
		t.Fatalf("new syncer actions = %q, want pause before start", got)
	}
	if !newStub.IsPaused() {
		t.Fatal("reloaded job is not paused")
	}
	if entry := readRegistryEntry(t, d, "abc12345"); !entry.Paused {
		t.Fatalf("registry entry not paused: %+v", entry)
	}
}

func TestReloadJobInvalidConfigLeavesOldRunning(t *testing.T) {
	tests := []struct {
		name     string
		contents string
	}{
		{name: "malformed yaml", contents: "sftp: [broken"},
		{name: "validation failure", contents: "sftp:\n  user: test\n  remote_path: /photos\nlocal_path: /tmp/dest\nsync:\n  interval: 60s\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			configPath := filepath.Join(dir, "bad.yaml")
			writeJobConfig(t, configPath, tt.contents)
			old := &stubJobSyncer{status: syncer.SyncStatus{Phase: syncer.PhaseIdle}}
			job := &Job{ID: "abc12345", Name: "Old Name", ConfigPath: configPath, AddedAt: time.Now(), syncer: old}
			d := newTestDaemon(t, job)
			d.newSyncer = func(*config.Config) jobSyncer {
				t.Fatal("factory called for an invalid config")
				return nil
			}

			_, err := d.ReloadJob("abc12345")
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("error = %v, want ErrInvalidConfig", err)
			}
			if len(old.actions) != 0 {
				t.Fatalf("old syncer actions = %v, want none", old.actions)
			}
			current, ok := d.GetJob("abc12345")
			if !ok || current.syncer != old || current.Name != "Old Name" {
				t.Fatalf("job altered after failed reload: %+v", current)
			}
		})
	}
}

func TestReloadJobStartFailureLeavesOldRunning(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "job.yaml")
	writeJobConfig(t, configPath, jobConfigYAML("New Name", filepath.Join(dir, "dest")))

	old := &stubJobSyncer{status: syncer.SyncStatus{Phase: syncer.PhaseIdle}}
	job := &Job{ID: "abc12345", Name: "Old Name", ConfigPath: configPath, AddedAt: time.Now(), syncer: old}
	d := newTestDaemon(t, job)
	newStub := &stubJobSyncer{startErr: errors.New("manifest load failed")}
	d.newSyncer = func(*config.Config) jobSyncer { return newStub }

	_, err := d.ReloadJob("abc12345")
	if err == nil || !strings.Contains(err.Error(), "start syncer") {
		t.Fatalf("error = %v, want start syncer failure", err)
	}
	if len(old.actions) != 0 {
		t.Fatalf("old syncer actions = %v, want none", old.actions)
	}
	current, _ := d.GetJob("abc12345")
	if current.syncer != old || current.Name != "Old Name" {
		t.Fatalf("job altered after failed start: %+v", current)
	}
	if len(newStub.actions) != 1 || newStub.actions[0] != "start" {
		t.Fatalf("new syncer actions = %v, want only start", newStub.actions)
	}
}

func TestReloadJobNotFound(t *testing.T) {
	d := newTestDaemon(t)
	_, err := d.ReloadJob("missing1")
	if !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("error = %v, want ErrJobNotFound", err)
	}
}

func TestReloadEndpoint(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "job.yaml")
	writeJobConfig(t, configPath, jobConfigYAML("Updated Name", filepath.Join(dir, "dest")))
	old := &stubJobSyncer{status: syncer.SyncStatus{Phase: syncer.PhaseIdle}}
	job := &Job{ID: "abc12345", ConfigPath: configPath, AddedAt: time.Now(), syncer: old}
	d := newTestDaemon(t, job)
	d.newSyncer = func(*config.Config) jobSyncer { return &stubJobSyncer{} }

	rec := serve(t, d, http.MethodPost, "/jobs/abc12345/reload", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusOK, rec.Body.String())
	}
	var got JobResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.ID != "abc12345" || got.Name != "Updated Name" {
		t.Fatalf("job = %+v", got)
	}
	if len(old.actions) != 1 || old.actions[0] != "stop" {
		t.Fatalf("old syncer actions = %v", old.actions)
	}
}

func TestReloadEndpointUnknownAndInvalid(t *testing.T) {
	d := newTestDaemon(t)
	if rec := serve(t, d, http.MethodPost, "/jobs/missing1/reload", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown status = %d, want %d (body %q)", rec.Code, http.StatusNotFound, rec.Body.String())
	}

	dir := t.TempDir()
	configPath := filepath.Join(dir, "bad.yaml")
	writeJobConfig(t, configPath, "sftp: [broken")
	old := &stubJobSyncer{}
	d = newTestDaemon(t, &Job{ID: "abc12345", ConfigPath: configPath, syncer: old})
	d.newSyncer = func(*config.Config) jobSyncer { t.Fatal("factory called"); return nil }

	rec := serve(t, d, http.MethodPost, "/jobs/abc12345/reload", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid status = %d, want %d (body %q)", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
	if len(old.actions) != 0 {
		t.Fatalf("old syncer actions = %v, want none", old.actions)
	}
}

func TestUpdateJobConfigEndpointWritesAndReloads(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "job.yaml")
	writeJobConfig(t, configPath, jobConfigYAML("Old Name", "/old/dest"))
	old := &stubJobSyncer{status: syncer.SyncStatus{Phase: syncer.PhaseIdle}}
	job := &Job{ID: "abc12345", Name: "Old Name", ConfigPath: configPath, AddedAt: time.Now(), syncer: old}
	d := newTestDaemon(t, job)
	newYAML := jobConfigYAML("New Name", filepath.Join(dir, "new-dest"))
	newStub := &stubJobSyncer{}
	d.newSyncer = func(*config.Config) jobSyncer { return newStub }

	rec := serve(t, d, http.MethodPut, "/jobs/abc12345/config", newYAML)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusOK, rec.Body.String())
	}
	var got JobResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.ID != "abc12345" || got.Name != "New Name" || got.LocalPath != filepath.Join(dir, "new-dest") {
		t.Fatalf("job = %+v", got)
	}

	onDisk, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if string(onDisk) != newYAML {
		t.Fatalf("config file = %q, want %q", onDisk, newYAML)
	}
	info, err := os.Stat(configPath)
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Fatalf("config mode = %o, want 600", perm)
	}
	if entry := readRegistryEntry(t, d, "abc12345"); entry.Name != "New Name" {
		t.Fatalf("registry entry = %+v", entry)
	}
	leftovers, _ := filepath.Glob(filepath.Join(dir, ".sftpsync-config-*"))
	if len(leftovers) != 0 {
		t.Fatalf("temp files left behind: %v", leftovers)
	}
}

func TestUpdateJobConfigEndpointInvalidLeavesConfigAndJobUntouched(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "job.yaml")
	original := jobConfigYAML("Old Name", "/old/dest")
	writeJobConfig(t, configPath, original)
	old := &stubJobSyncer{status: syncer.SyncStatus{Phase: syncer.PhaseIdle}}
	job := &Job{ID: "abc12345", Name: "Old Name", ConfigPath: configPath, AddedAt: time.Now(), syncer: old}
	d := newTestDaemon(t, job)
	d.newSyncer = func(*config.Config) jobSyncer { t.Fatal("factory called for invalid config"); return nil }

	rec := serve(t, d, http.MethodPut, "/jobs/abc12345/config", "sftp: [broken")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
	onDisk, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if string(onDisk) != original {
		t.Fatalf("config file changed: %q", onDisk)
	}
	if len(old.actions) != 0 {
		t.Fatalf("old syncer actions = %v, want none", old.actions)
	}
	leftovers, _ := filepath.Glob(filepath.Join(dir, ".sftpsync-config-*"))
	if len(leftovers) != 0 {
		t.Fatalf("temp files left behind: %v", leftovers)
	}
}

func TestUpdateJobConfigEndpointRejectsEmptyAndUnknown(t *testing.T) {
	d := newTestDaemon(t)
	if rec := serve(t, d, http.MethodPut, "/jobs/missing1/config", "name: x\n"); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown status = %d, want %d (body %q)", rec.Code, http.StatusNotFound, rec.Body.String())
	}

	dir := t.TempDir()
	configPath := filepath.Join(dir, "job.yaml")
	writeJobConfig(t, configPath, jobConfigYAML("Old Name", "/old/dest"))
	old := &stubJobSyncer{}
	d = newTestDaemon(t, &Job{ID: "abc12345", ConfigPath: configPath, syncer: old})
	d.newSyncer = func(*config.Config) jobSyncer { t.Fatal("factory called for empty body"); return nil }

	for _, body := range []string{"", "   \n\t"} {
		rec := serve(t, d, http.MethodPut, "/jobs/abc12345/config", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body %q status = %d, want %d (body %q)", body, rec.Code, http.StatusBadRequest, rec.Body.String())
		}
	}
	if len(old.actions) != 0 {
		t.Fatalf("old syncer actions = %v, want none", old.actions)
	}
}

func TestUpdateJobConfigEndpointRestoresOriginalOnReloadFailure(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "job.yaml")
	original := jobConfigYAML("Old Name", "/old/dest")
	writeJobConfig(t, configPath, original)
	old := &stubJobSyncer{status: syncer.SyncStatus{Phase: syncer.PhaseIdle}}
	job := &Job{ID: "abc12345", Name: "Old Name", ConfigPath: configPath, AddedAt: time.Now(), syncer: old}
	d := newTestDaemon(t, job)
	d.newSyncer = func(*config.Config) jobSyncer {
		return &stubJobSyncer{startErr: errors.New("manifest load failed")}
	}

	rec := serve(t, d, http.MethodPut, "/jobs/abc12345/config", jobConfigYAML("New Name", filepath.Join(dir, "new-dest")))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusInternalServerError, rec.Body.String())
	}
	onDisk, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if string(onDisk) != original {
		t.Fatalf("config file was not restored: %q", onDisk)
	}
	if len(old.actions) != 0 {
		t.Fatalf("old syncer actions = %v, want none", old.actions)
	}
	current, _ := d.GetJob("abc12345")
	if current.syncer != old || current.Name != "Old Name" {
		t.Fatalf("job altered after failed reload: %+v", current)
	}
	leftovers, _ := filepath.Glob(filepath.Join(dir, ".sftpsync-config-*"))
	if len(leftovers) != 0 {
		t.Fatalf("temp files left behind: %v", leftovers)
	}
}

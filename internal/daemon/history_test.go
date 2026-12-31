package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r1chjames/sftp-sync/internal/config"
	"github.com/r1chjames/sftp-sync/internal/state"
	"github.com/r1chjames/sftp-sync/internal/syncer"
)

type historyStubSyncer struct {
	stubJobSyncer
	historyFn func(state.HistoryEntry)
}

func (s *historyStubSyncer) SetHistory(fn func(state.HistoryEntry)) {
	s.historyFn = fn
}

func decodeHistory(t *testing.T, rec *httptest.ResponseRecorder) state.HistoryPage {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusOK, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content type = %q, want application/json", ct)
	}
	var page state.HistoryPage
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode history: %v (body %q)", err, rec.Body.String())
	}
	return page
}

func TestJobHistoryEndpointContract(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	base := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)

	job := testJob("abc12345", base, syncer.SyncStatus{})
	job.history = state.NewHistoryStore(jobHistoryPath(job.ID))
	want := []state.HistoryEntry{
		{Time: base, Path: "/photos/a.jpg", Outcome: state.OutcomeImported, Bytes: 101},
		{Time: base.Add(time.Minute), Path: "/photos/b.jpg", Outcome: state.OutcomeRenamed, Bytes: 202, Detail: "renamed to /photos/b-1.jpg"},
		{Time: base.Add(2 * time.Minute), Path: "/photos/c.jpg", Outcome: state.OutcomeSkipped, Bytes: 0},
		{Time: base.Add(3 * time.Minute), Path: "/photos/d.jpg", Outcome: state.OutcomeFailed, Bytes: 0, Error: "permission denied"},
	}
	for _, e := range want {
		if err := job.history.Append(e); err != nil {
			t.Fatalf("append history: %v", err)
		}
	}
	d := newTestDaemon(t, job)

	rec := serve(t, d, http.MethodGet, "/jobs/abc12345/history", "")
	page := decodeHistory(t, rec)
	if page.NextCursor != "" {
		t.Fatalf("next_cursor = %q, want empty", page.NextCursor)
	}
	if len(page.Items) != len(want) {
		t.Fatalf("items = %d, want %d", len(page.Items), len(want))
	}
	// Newest first.
	for i, got := range page.Items {
		w := want[len(want)-1-i]
		if !got.Time.Equal(w.Time) || got.Path != w.Path || got.Outcome != w.Outcome ||
			got.Bytes != w.Bytes || got.Detail != w.Detail || got.Error != w.Error {
			t.Fatalf("item[%d] = %+v, want %+v", i, got, w)
		}
	}

	var raw struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode raw: %v", err)
	}
	for i, item := range raw.Items {
		for _, key := range []string{"time", "path", "outcome", "bytes"} {
			if _, ok := item[key]; !ok {
				t.Fatalf("item[%d] missing %q: %v", i, key, item)
			}
		}
	}
	if raw.Items[2]["detail"] != "renamed to /photos/b-1.jpg" {
		t.Fatalf("renamed detail = %v", raw.Items[2]["detail"])
	}
	if raw.Items[0]["error"] != "permission denied" {
		t.Fatalf("failed error = %v", raw.Items[0]["error"])
	}

	// outcome filter.
	filtered := decodeHistory(t, serve(t, d, http.MethodGet, "/jobs/abc12345/history?outcome=renamed", ""))
	if len(filtered.Items) != 1 || filtered.Items[0].Outcome != state.OutcomeRenamed {
		t.Fatalf("filtered items = %+v, want only renamed", filtered.Items)
	}

	// Pagination: pages must concatenate to the full order with no gaps or duplicates.
	first := decodeHistory(t, serve(t, d, http.MethodGet, "/jobs/abc12345/history?limit=2", ""))
	if len(first.Items) != 2 || first.NextCursor == "" {
		t.Fatalf("first page = %+v, want 2 items and next_cursor", first)
	}
	second := decodeHistory(t, serve(t, d, http.MethodGet, "/jobs/abc12345/history?limit=2&cursor="+first.NextCursor, ""))
	if len(second.Items) != 2 || second.NextCursor != "" {
		t.Fatalf("second page = %+v, want 2 items and no next_cursor", second)
	}
	combined := append(append([]state.HistoryEntry{}, first.Items...), second.Items...)
	if len(combined) != len(page.Items) {
		t.Fatalf("combined = %d, want %d", len(combined), len(page.Items))
	}
	for i := range combined {
		if combined[i] != page.Items[i] {
			t.Fatalf("combined[%d] = %+v, want %+v", i, combined[i], page.Items[i])
		}
	}

	// Invalid inputs.
	for _, target := range []string{
		"/jobs/abc12345/history?outcome=bogus",
		"/jobs/abc12345/history?limit=abc",
		"/jobs/abc12345/history?limit=0",
		"/jobs/abc12345/history?limit=-1",
		"/jobs/abc12345/history?cursor=YWJj",
	} {
		rec := serve(t, d, http.MethodGet, target, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want %d (body %q)", target, rec.Code, http.StatusBadRequest, rec.Body.String())
		}
	}
	if rec := serve(t, d, http.MethodGet, "/jobs/missing1/history", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown job status = %d, want %d (body %q)", rec.Code, http.StatusNotFound, rec.Body.String())
	}
}

func TestJobHistoryEmpty(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	job := testJob("abc12345", time.Now(), syncer.SyncStatus{})
	d := newTestDaemon(t, job)

	rec := serve(t, d, http.MethodGet, "/jobs/abc12345/history", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, http.StatusOK, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content type = %q, want application/json", ct)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"items":[]`) {
		t.Fatalf("body = %q, want empty items array", body)
	}
	if strings.Contains(body, "next_cursor") {
		t.Fatalf("body = %q, want no next_cursor", body)
	}
}

func TestReloadJobWiresHistory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	configPath := filepath.Join(dir, "job.yaml")
	writeJobConfig(t, configPath, jobConfigYAML("Reload Job", filepath.Join(dir, "dest")))

	old := &stubJobSyncer{status: syncer.SyncStatus{Phase: syncer.PhaseIdle}}
	job := testJob("abc12345", time.Now(), syncer.SyncStatus{})
	job.ConfigPath = configPath
	job.syncer = old
	job.history = state.NewHistoryStore(jobHistoryPath(job.ID))
	oldEntry := state.HistoryEntry{
		Time:    time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC),
		Path:    "/photos/old.jpg",
		Outcome: state.OutcomeImported,
		Bytes:   10,
	}
	if err := job.history.Append(oldEntry); err != nil {
		t.Fatalf("append old history: %v", err)
	}
	d := newTestDaemon(t, job)
	stub := &historyStubSyncer{}
	d.newSyncer = func(*config.Config) jobSyncer { return stub }

	if _, err := d.ReloadJob("abc12345"); err != nil {
		t.Fatalf("ReloadJob: %v", err)
	}
	if stub.historyFn == nil {
		t.Fatal("reloaded syncer did not receive a history callback")
	}
	newEntry := state.HistoryEntry{
		Time:    time.Date(2024, 6, 15, 12, 1, 0, 0, time.UTC),
		Path:    "/photos/new.jpg",
		Outcome: state.OutcomeImported,
		Bytes:   20,
	}
	stub.historyFn(newEntry)

	page := decodeHistory(t, serve(t, d, http.MethodGet, "/jobs/abc12345/history", ""))
	if len(page.Items) != 2 {
		t.Fatalf("items = %+v, want 2", page.Items)
	}
	if page.Items[0].Path != newEntry.Path || page.Items[1].Path != oldEntry.Path {
		t.Fatalf("items = %+v, want new then old", page.Items)
	}
	d.Shutdown()
}

func TestAddJobWiresHistory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	configPath := filepath.Join(dir, "job.yaml")
	writeJobConfig(t, configPath, jobConfigYAML("Add Job", filepath.Join(dir, "dest")))

	d := newTestDaemon(t)
	stub := &historyStubSyncer{}
	d.newSyncer = func(*config.Config) jobSyncer { return stub }

	job, err := d.AddJob(configPath)
	if err != nil {
		t.Fatalf("AddJob: %v", err)
	}
	if stub.historyFn == nil {
		t.Fatal("added syncer did not receive a history callback")
	}
	entry := state.HistoryEntry{
		Time:    time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC),
		Path:    "/photos/added.jpg",
		Outcome: state.OutcomeRenamed,
		Bytes:   42,
		Detail:  "renamed to /photos/added-1.jpg",
	}
	stub.historyFn(entry)

	page := decodeHistory(t, serve(t, d, http.MethodGet, "/jobs/"+job.ID+"/history", ""))
	if len(page.Items) != 1 || page.Items[0] != entry {
		t.Fatalf("items = %+v, want %+v", page.Items, entry)
	}
	if _, err := os.Stat(jobHistoryPath(job.ID)); err != nil {
		t.Fatalf("history file missing at %s: %v", jobHistoryPath(job.ID), err)
	}
	d.Shutdown()
}

func TestLoadRegistryWiresHistoryAcrossRestart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	configPath := filepath.Join(dir, "job.yaml")
	writeJobConfig(t, configPath, jobConfigYAML("Restored Job", filepath.Join(dir, "dest")))

	d := newTestDaemon(t)
	data, err := json.Marshal(registryFile{Jobs: []registryEntry{{
		ID:         "restart1",
		Name:       "Restored Job",
		ConfigPath: configPath,
		AddedAt:    time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC),
	}}})
	if err != nil {
		t.Fatalf("marshal registry: %v", err)
	}
	if err := os.WriteFile(d.registryPath, data, 0644); err != nil {
		t.Fatalf("write registry: %v", err)
	}

	stub := &historyStubSyncer{}
	d.newSyncer = func(*config.Config) jobSyncer { return stub }
	if err := d.loadRegistry(); err != nil {
		t.Fatalf("loadRegistry: %v", err)
	}
	defer d.Shutdown()
	if stub.historyFn == nil {
		t.Fatal("restored syncer did not receive a history callback")
	}
	entry := state.HistoryEntry{
		Time:    time.Date(2024, 6, 15, 12, 5, 0, 0, time.UTC),
		Path:    "/photos/restored.jpg",
		Outcome: state.OutcomeFailed,
		Error:   "copy failed",
	}
	stub.historyFn(entry)

	d2 := newTestDaemon(t)
	d2.registryPath = d.registryPath
	stub2 := &historyStubSyncer{}
	d2.newSyncer = func(*config.Config) jobSyncer { return stub2 }
	if err := d2.loadRegistry(); err != nil {
		t.Fatalf("second loadRegistry: %v", err)
	}
	defer d2.Shutdown()

	page := decodeHistory(t, serve(t, d2, http.MethodGet, "/jobs/restart1/history", ""))
	if len(page.Items) != 1 || page.Items[0] != entry {
		t.Fatalf("items = %+v, want %+v", page.Items, entry)
	}
}

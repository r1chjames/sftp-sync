package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/r1chjames/sftp-sync/internal/syncer"
)

// stubJobSyncer records control actions and lets tests publish an arbitrary
// status, so handlers can be exercised without SFTP.
type stubJobSyncer struct {
	status   syncer.SyncStatus
	actions  []string
	startErr error
}

func (s *stubJobSyncer) Start(context.Context) error {
	s.actions = append(s.actions, "start")
	return s.startErr
}

func (s *stubJobSyncer) Status() syncer.SyncStatus { return s.status }
func (s *stubJobSyncer) Stop()                     { s.actions = append(s.actions, "stop") }

func (s *stubJobSyncer) IsPaused() bool { return s.status.Paused }

func (s *stubJobSyncer) SyncNow() { s.actions = append(s.actions, "sync") }

func (s *stubJobSyncer) Pause() {
	s.actions = append(s.actions, "pause")
	s.status.Paused = true
	s.status.Phase = syncer.PhasePaused
}

func (s *stubJobSyncer) Resume() {
	s.actions = append(s.actions, "resume")
	s.status.Paused = false
	s.status.Phase = syncer.PhaseScanning
}

func TestJobToResponseWithoutLastError(t *testing.T) {
	addedAt := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)
	job := &Job{
		ID:         "abc12345",
		ConfigPath: "/tmp/photos.yaml",
		AddedAt:    addedAt,
		LocalPath:  "/Volumes/Photos",
		syncer: &stubJobSyncer{status: syncer.SyncStatus{
			Phase:         syncer.PhaseIdle,
			FilesTotal:    12,
			EligibleFiles: 12,
		}},
	}

	got := job.toResponse()
	if got.ID != job.ID || got.ConfigPath != job.ConfigPath || !got.AddedAt.Equal(addedAt) {
		t.Fatalf("job identity not mapped: %+v", got)
	}
	// The destination is exposed read-only so clients such as the menu-bar app
	// can reveal it without parsing the config file themselves.
	if got.LocalPath != "/Volumes/Photos" {
		t.Fatalf("local path = %q, want %q", got.LocalPath, "/Volumes/Photos")
	}
	if got.Status.Phase != "idle" || got.Status.FilesTotal != 12 || got.Status.EligibleFiles != 12 {
		t.Fatalf("status not mapped: %+v", got.Status)
	}
	if got.Status.LastError != "" {
		t.Fatalf("last error = %q, want empty", got.Status.LastError)
	}
}

func TestJobToResponseName(t *testing.T) {
	tests := []struct {
		name       string
		jobName    string
		configPath string
		want       string
	}{
		{name: "configured name", jobName: "Sony A7IV", configPath: "/tmp/photos.yaml", want: "Sony A7IV"},
		{name: "falls back to config stem", configPath: "/home/me/photos.yaml", want: "photos"},
		{name: "falls back to job ID", want: "abc12345"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			job := &Job{
				ID:         "abc12345",
				Name:       tt.jobName,
				ConfigPath: tt.configPath,
				syncer:     &stubJobSyncer{status: syncer.SyncStatus{Phase: syncer.PhaseIdle}},
			}
			if got := job.DisplayName(); got != tt.want {
				t.Fatalf("DisplayName() = %q, want %q", got, tt.want)
			}
			if got := job.toResponse().Name; got != tt.want {
				t.Fatalf("toResponse().Name = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestJobToResponseConvertsLastErrorAtBoundary(t *testing.T) {
	startedAt := time.Date(2024, 6, 15, 12, 5, 0, 0, time.UTC)
	lastSuccess := startedAt.Add(-time.Hour)
	job := &Job{
		ID: "abc12345",
		syncer: &stubJobSyncer{status: syncer.SyncStatus{
			Phase:              syncer.PhaseError,
			LastSuccessfulSync: lastSuccess,
			BatchTotal:         3,
			Completed:          1,
			Failed:             1,
			Remaining:          1,
			Pending:            1,
			CurrentFile:        "/photos/b.jpg",
			StartedAt:          startedAt,
			LastError:          errors.New("copy failed"),
		}},
	}

	got := job.toResponse().Status
	if got.LastError != "copy failed" {
		t.Fatalf("last error = %q, want %q", got.LastError, "copy failed")
	}
	if got.Phase != "error" || got.BatchTotal != 3 || got.Completed != 1 || got.Failed != 1 || got.Remaining != 1 || got.Pending != 1 {
		t.Fatalf("batch status not mapped: %+v", got)
	}
	if got.CurrentFile != "/photos/b.jpg" || !got.StartedAt.Equal(startedAt) || !got.LastSuccessfulSync.Equal(lastSuccess) {
		t.Fatalf("live status not mapped: %+v", got)
	}
}

func TestJobToResponsePausedBySchedule(t *testing.T) {
	job := &Job{
		ID: "abc12345",
		syncer: &stubJobSyncer{status: syncer.SyncStatus{
			Phase:            syncer.PhasePaused,
			PausedBySchedule: true,
		}},
	}

	got := job.toResponse().Status
	if !got.PausedBySchedule {
		t.Fatal("paused_by_schedule = false, want true")
	}
	if got.Paused {
		t.Fatal("paused = true for a schedule-only pause")
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal status: %v", err)
	}
	if !strings.Contains(string(raw), `"paused_by_schedule":true`) {
		t.Fatalf("json = %s, want paused_by_schedule:true", raw)
	}

	idle := &Job{
		ID:     "abc12345",
		syncer: &stubJobSyncer{status: syncer.SyncStatus{Phase: syncer.PhaseIdle}},
	}
	rawIdle, err := json.Marshal(idle.toResponse().Status)
	if err != nil {
		t.Fatalf("marshal idle status: %v", err)
	}
	if strings.Contains(string(rawIdle), "paused_by_schedule") {
		t.Fatalf("json = %s, want paused_by_schedule omitted when false", rawIdle)
	}
}

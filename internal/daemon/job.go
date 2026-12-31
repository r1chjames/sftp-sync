package daemon

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/r1chjames/sftp-sync/internal/state"
	"github.com/r1chjames/sftp-sync/internal/syncer"
)

// jobSyncer is the part of a syncer a managed job needs. It is an interface so
// the daemon, its HTTP handlers, and its tests can run without SFTP.
type jobSyncer interface {
	Start(context.Context) error
	Status() syncer.SyncStatus
	Stop()
	SyncNow()
	Pause()
	Resume()
	IsPaused() bool
}

// Job represents a managed sync job.
type Job struct {
	ID string `json:"id"`
	// Name is the optional human-readable label from the job's config. Empty
	// when unset; clients fall back to DisplayName.
	Name       string    `json:"name,omitempty"`
	ConfigPath string    `json:"config_path"`
	AddedAt    time.Time `json:"added_at"`
	// LocalPath is the configured destination directory, read from the config
	// when the job is added or restored. It is exposed read-only so clients can
	// reveal the destination without parsing the config file themselves.
	LocalPath string `json:"local_path,omitempty"`
	syncer    jobSyncer
	history   *state.HistoryStore
}

// JobResponse is the JSON-serialisable representation of a Job including live status.
type JobResponse struct {
	ID         string         `json:"id"`
	Name       string         `json:"name,omitempty"`
	ConfigPath string         `json:"config_path"`
	AddedAt    time.Time      `json:"added_at"`
	LocalPath  string         `json:"local_path,omitempty"`
	Status     StatusResponse `json:"status"`
}

// DisplayName returns the job's configured name, falling back to the config
// filename stem and then the job ID when no name was set.
func (j *Job) DisplayName() string {
	if j.Name != "" {
		return j.Name
	}
	return displayName(j.ConfigPath, j.ID)
}

// DisplayName returns the job's configured name, falling back to the config
// filename stem and then the job ID when no name was set.
func (r JobResponse) DisplayName() string {
	if r.Name != "" {
		return r.Name
	}
	return displayName(r.ConfigPath, r.ID)
}

func displayName(configPath, id string) string {
	if configPath != "" {
		base := filepath.Base(configPath)
		if stem := strings.TrimSuffix(base, filepath.Ext(base)); stem != "" {
			return stem
		}
	}
	return id
}

// StatusResponse mirrors syncer.SyncStatus for JSON serialisation.
type StatusResponse struct {
	Phase              string    `json:"phase"`
	Paused             bool      `json:"paused"`
	PausedBySchedule   bool      `json:"paused_by_schedule,omitempty"`
	LastSync           time.Time `json:"last_sync,omitempty"`
	LastSuccessfulSync time.Time `json:"last_successful_sync,omitempty"`
	FilesTotal         int       `json:"files_total"`
	Pending            int       `json:"pending"`
	EligibleFiles      int       `json:"eligible_files"`
	BatchTotal         int       `json:"batch_total"`
	Completed          int       `json:"completed"`
	Failed             int       `json:"failed"`
	Skipped            int       `json:"skipped"`
	Remaining          int       `json:"remaining"`
	BytesTotal         int64     `json:"bytes_total"`
	BytesCompleted     int64     `json:"bytes_completed"`

	CurrentFile               string    `json:"current_file,omitempty"`
	CurrentFileBytesTotal     int64     `json:"current_file_bytes_total"`
	CurrentFileBytesCompleted int64     `json:"current_file_bytes_completed"`
	StartedAt                 time.Time `json:"started_at,omitempty"`
	LastError                 string    `json:"last_error,omitempty"`
}

func (j *Job) toResponse() JobResponse {
	st := j.syncer.Status()
	sr := StatusResponse{
		Phase:              string(st.Phase),
		Paused:             st.Paused,
		PausedBySchedule:   st.PausedBySchedule,
		LastSync:           st.LastSync,
		LastSuccessfulSync: st.LastSuccessfulSync,
		FilesTotal:         st.FilesTotal,
		Pending:            st.Pending,
		EligibleFiles:      st.EligibleFiles,
		BatchTotal:         st.BatchTotal,
		Completed:          st.Completed,
		Failed:             st.Failed,
		Skipped:            st.Skipped,
		Remaining:          st.Remaining,
		BytesTotal:         st.BytesTotal,
		BytesCompleted:     st.BytesCompleted,

		CurrentFile:               st.CurrentFile,
		CurrentFileBytesTotal:     st.CurrentFileBytesTotal,
		CurrentFileBytesCompleted: st.CurrentFileBytesCompleted,
		StartedAt:                 st.StartedAt,
	}
	if st.LastError != nil {
		sr.LastError = st.LastError.Error()
	}
	return JobResponse{
		ID:         j.ID,
		Name:       j.DisplayName(),
		ConfigPath: j.ConfigPath,
		AddedAt:    j.AddedAt,
		LocalPath:  j.LocalPath,
		Status:     sr,
	}
}

package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/r1chjames/sftp-sync/internal/config"
	"github.com/r1chjames/sftp-sync/internal/state"
	"github.com/r1chjames/sftp-sync/internal/syncer"
)

const dataDir = "~/.local/share/sftpsync"

func jobHistoryPath(id string) string {
	return config.ExpandHome(dataDir + "/jobs/" + id + ".history.jsonl")
}

func newJobHistory(id string) *state.HistoryStore {
	return state.NewHistoryStore(jobHistoryPath(id))
}

func attachJobHistory(s jobSyncer, store *state.HistoryStore, id string) {
	if h, ok := s.(interface {
		SetHistory(func(state.HistoryEntry))
	}); ok {
		h.SetHistory(func(entry state.HistoryEntry) {
			if err := store.Append(entry); err != nil {
				slog.Warn("job history append failed", "job_id", id, "error", err)
			}
		})
	}
}

// SocketPath returns the path to the daemon's Unix socket.
func SocketPath() string {
	return config.ExpandHome(dataDir + "/daemon.sock")
}

// ErrJobNotFound reports that a job with the requested ID does not exist.
var ErrJobNotFound = errors.New("job not found")

// ErrInvalidConfig reports that a job config file failed to load or validate.
var ErrInvalidConfig = errors.New("invalid config")

// Daemon manages a collection of independent sync jobs.
type Daemon struct {
	registryPath string
	ctx          context.Context
	cancel       context.CancelFunc
	mu           sync.RWMutex
	jobs         map[string]*Job

	// newSyncer builds the syncer for a job config. It is a field so tests can
	// substitute a stub and exercise reloads without SFTP.
	newSyncer func(*config.Config) jobSyncer
}

func (d *Daemon) buildSyncer(cfg *config.Config) jobSyncer {
	if d.newSyncer != nil {
		return d.newSyncer(cfg)
	}
	return syncer.New(cfg)
}

// New creates a Daemon. Call Start to restore persisted jobs, then ServeAPI to
// accept control connections.
func New() *Daemon {
	ctx, cancel := context.WithCancel(context.Background())
	return &Daemon{
		registryPath: config.ExpandHome(dataDir + "/registry.json"),
		ctx:          ctx,
		cancel:       cancel,
		jobs:         make(map[string]*Job),
	}
}

// Start restores jobs from the persisted registry and starts their syncers.
func (d *Daemon) Start() error {
	return d.loadRegistry()
}

// Shutdown stops all running syncers and cancels the daemon context.
func (d *Daemon) Shutdown() {
	d.mu.RLock()
	jobs := make([]*Job, 0, len(d.jobs))
	for _, j := range d.jobs {
		jobs = append(jobs, j)
	}
	d.mu.RUnlock()

	for _, j := range jobs {
		j.syncer.Stop()
	}
	d.cancel()
}

// AddJob loads the config at configPath, starts a new Syncer, and persists
// the job to the registry.
func (d *Daemon) AddJob(configPath string) (*Job, error) {
	cfg, err := config.Load(configPath)
	if err != nil {
		slog.Warn("job config load failed", "config_path", configPath, "error", err)
		return nil, fmt.Errorf("load config: %w", err)
	}

	id := newID()
	// Override state path so each job has its own manifest.
	cfg.StatePath = config.ExpandHome(dataDir + "/jobs/" + id + ".json")
	store := newJobHistory(id)

	s := d.buildSyncer(cfg)
	attachJobHistory(s, store, id)
	if err := s.Start(d.ctx); err != nil {
		slog.Error("job syncer start failed", "job_id", id, "job_name", cfg.Name, "error", err)
		return nil, fmt.Errorf("start syncer: %w", err)
	}

	job := &Job{
		ID:         id,
		Name:       cfg.Name,
		ConfigPath: configPath,
		AddedAt:    time.Now(),
		LocalPath:  cfg.LocalPath,
		syncer:     s,
		history:    store,
	}

	d.mu.Lock()
	d.jobs[id] = job
	d.mu.Unlock()

	if err := d.saveRegistry(); err != nil {
		slog.Error("job registry save failed", "job_id", id, "job_name", cfg.Name, "error", err)
		return job, err
	}
	slog.Info("job added", "job_id", id, "job_name", cfg.Name, "config_path", configPath)
	return job, nil
}

// ReloadJob loads the job's config again and swaps in a fresh syncer while
// keeping the job's ID, manifest path, AddedAt, and paused state. A config
// error or a failed start leaves the running job untouched.
func (d *Daemon) ReloadJob(id string) (*Job, error) {
	job, ok := d.GetJob(id)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrJobNotFound, id)
	}

	cfg, err := config.Load(job.ConfigPath)
	if err != nil {
		slog.Warn("job reload config load failed", "job_id", id, "job_name", job.Name, "config_path", job.ConfigPath, "error", err)
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	// Keep the existing manifest so the reload does not re-download everything.
	cfg.StatePath = config.ExpandHome(dataDir + "/jobs/" + id + ".json")
	store := newJobHistory(id)

	paused := job.syncer.IsPaused()
	s := d.buildSyncer(cfg)
	attachJobHistory(s, store, id)
	if paused {
		// Pause before Start so the new run loop's first gate check already sees
		// the paused state and never opens an SFTP connection on reload.
		s.Pause()
	}
	if err := s.Start(d.ctx); err != nil {
		slog.Error("job reload syncer start failed", "job_id", id, "job_name", cfg.Name, "error", err)
		return nil, fmt.Errorf("start syncer: %w", err)
	}

	d.mu.Lock()
	current, ok := d.jobs[id]
	if !ok {
		d.mu.Unlock()
		s.Stop()
		return nil, fmt.Errorf("%w: %s", ErrJobNotFound, id)
	}
	old := current.syncer
	current.syncer = s
	current.Name = cfg.Name
	current.LocalPath = cfg.LocalPath
	current.history = store
	d.mu.Unlock()

	old.Stop()

	if err := d.saveRegistry(); err != nil {
		slog.Error("job registry save failed", "job_id", id, "job_name", cfg.Name, "error", err)
		return current, err
	}
	slog.Info("job reloaded", "job_id", id, "job_name", cfg.Name, "config_path", current.ConfigPath)
	return current, nil
}

// UpdateJobConfig validates and atomically replaces the job's config file with
// yamlData, then reloads the job. On a failed validation or reload the original
// config file and the running syncer are left untouched.
func (d *Daemon) UpdateJobConfig(id string, yamlData []byte) (*Job, error) {
	job, ok := d.GetJob(id)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrJobNotFound, id)
	}
	if len(bytes.TrimSpace(yamlData)) == 0 {
		return nil, fmt.Errorf("%w: empty config", ErrInvalidConfig)
	}

	configPath := job.ConfigPath
	tmpPath, err := writeTempConfig(filepath.Dir(configPath), yamlData)
	if err != nil {
		return nil, fmt.Errorf("write config temp: %w", err)
	}
	renamed := false
	defer func() {
		if !renamed {
			os.Remove(tmpPath)
		}
	}()

	if _, err := config.Load(tmpPath); err != nil {
		slog.Warn("job config validation failed", "job_id", id, "job_name", job.Name, "error", err)
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}

	origData, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("read current config: %w", err)
	}
	var origMode os.FileMode = 0600
	if info, err := os.Stat(configPath); err == nil {
		origMode = info.Mode().Perm()
	}

	if err := os.Rename(tmpPath, configPath); err != nil {
		return nil, fmt.Errorf("replace config: %w", err)
	}
	renamed = true

	reloaded, err := d.ReloadJob(id)
	if err != nil {
		if restoreErr := restoreFile(configPath, origData, origMode); restoreErr != nil {
			slog.Error("job config restore failed", "job_id", id, "job_name", job.Name, "error", restoreErr)
			return nil, fmt.Errorf("%w (restore config: %v)", err, restoreErr)
		}
		return nil, err
	}
	return reloaded, nil
}

func writeTempConfig(dir string, data []byte) (string, error) {
	f, err := os.CreateTemp(dir, ".sftpsync-config-*")
	if err != nil {
		return "", err
	}
	name := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(name)
		return "", err
	}
	if err := os.Chmod(name, 0600); err != nil {
		os.Remove(name)
		return "", err
	}
	return name, nil
}

func restoreFile(path string, data []byte, mode os.FileMode) error {
	tmp, err := writeTempConfig(filepath.Dir(path), data)
	if err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// RemoveJob stops and removes the job with the given ID.
func (d *Daemon) RemoveJob(id string) error {
	d.mu.Lock()
	job, ok := d.jobs[id]
	if !ok {
		d.mu.Unlock()
		return fmt.Errorf("job %s not found", id)
	}
	delete(d.jobs, id)
	d.mu.Unlock()

	go job.syncer.Stop()
	slog.Info("job removed", "job_id", id, "job_name", job.Name)
	if err := d.saveRegistry(); err != nil {
		slog.Error("job registry save failed", "job_id", id, "job_name", job.Name, "error", err)
		return err
	}
	return nil
}

// ListJobs returns all current jobs in a stable order.
func (d *Daemon) ListJobs() []*Job {
	d.mu.RLock()
	jobs := make([]*Job, 0, len(d.jobs))
	for _, j := range d.jobs {
		jobs = append(jobs, j)
	}
	d.mu.RUnlock()

	return sortJobs(jobs)
}

// sortJobs orders jobs by when they were added, then by ID. Jobs live in a
// map, whose iteration order is random; clients poll the API for display, so
// the order must not change between refreshes.
func sortJobs(jobs []*Job) []*Job {
	sort.Slice(jobs, func(i, k int) bool {
		if !jobs[i].AddedAt.Equal(jobs[k].AddedAt) {
			return jobs[i].AddedAt.Before(jobs[k].AddedAt)
		}
		return jobs[i].ID < jobs[k].ID
	})
	return jobs
}

// GetJob returns the job with the given ID.
func (d *Daemon) GetJob(id string) (*Job, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	j, ok := d.jobs[id]
	return j, ok
}

type registryFile struct {
	Jobs []registryEntry `json:"jobs"`
}

type registryEntry struct {
	ID         string    `json:"id"`
	Name       string    `json:"name,omitempty"`
	ConfigPath string    `json:"config_path"`
	AddedAt    time.Time `json:"added_at"`

	// Paused is omitted when false, so registries written by earlier versions
	// remain byte-compatible and an absent field reads as not paused.
	Paused bool `json:"paused,omitempty"`
}

// newRegistryEntries renders jobs in their persisted form, in the same stable
// order used by the API.
func newRegistryEntries(jobs []*Job) []registryEntry {
	sorted := sortJobs(jobs)
	entries := make([]registryEntry, 0, len(sorted))
	for _, j := range sorted {
		entries = append(entries, registryEntry{
			ID:         j.ID,
			Name:       j.Name,
			ConfigPath: j.ConfigPath,
			AddedAt:    j.AddedAt,
			Paused:     j.syncer != nil && j.syncer.IsPaused(),
		})
	}
	return entries
}

// parseRegistry decodes a registry file. An absent paused field leaves the job
// active, so registries written before pause existed still load.
func parseRegistry(data []byte) (registryFile, error) {
	var reg registryFile
	if err := json.Unmarshal(data, &reg); err != nil {
		return registryFile{}, fmt.Errorf("parse registry: %w", err)
	}
	return reg, nil
}

func (d *Daemon) loadRegistry() error {
	data, err := os.ReadFile(d.registryPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read registry: %w", err)
	}

	reg, err := parseRegistry(data)
	if err != nil {
		return err
	}

	for _, entry := range reg.Jobs {
		cfg, err := config.Load(entry.ConfigPath)
		if err != nil {
			slog.Warn("skipping job: config load failed", "job_id", entry.ID, "config_path", entry.ConfigPath, "error", err)
			continue
		}
		cfg.StatePath = config.ExpandHome(dataDir + "/jobs/" + entry.ID + ".json")
		store := newJobHistory(entry.ID)

		s := d.buildSyncer(cfg)
		attachJobHistory(s, store, entry.ID)
		if entry.Paused {
			// Pause before Start so the run loop's first gate check already
			// sees the paused state. Pausing after Start would race the
			// startup cycle and could open an SFTP connection.
			s.Pause()
		}
		if err := s.Start(d.ctx); err != nil {
			slog.Warn("skipping job: syncer start failed", "job_id", entry.ID, "error", err)
			continue
		}

		name := cfg.Name
		if name == "" {
			name = entry.Name
		}
		d.jobs[entry.ID] = &Job{
			ID:         entry.ID,
			Name:       name,
			ConfigPath: entry.ConfigPath,
			AddedAt:    entry.AddedAt,
			LocalPath:  cfg.LocalPath,
			syncer:     s,
			history:    store,
		}
		slog.Info("restored job", "job_id", entry.ID, "job_name", name, "config_path", entry.ConfigPath)
	}
	return nil
}

func (d *Daemon) saveRegistry() error {
	d.mu.RLock()
	jobs := make([]*Job, 0, len(d.jobs))
	for _, j := range d.jobs {
		jobs = append(jobs, j)
	}
	d.mu.RUnlock()

	reg := registryFile{Jobs: newRegistryEntries(jobs)}

	if err := os.MkdirAll(filepath.Dir(d.registryPath), 0755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}

	data, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}

	tmp := d.registryPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return os.Rename(tmp, d.registryPath)
}

func newID() string {
	b := make([]byte, 4)
	rand.Read(b)
	return hex.EncodeToString(b)
}

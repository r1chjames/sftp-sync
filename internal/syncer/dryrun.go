package syncer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/r1chjames/sftp-sync/internal/config"
	sftpclient "github.com/r1chjames/sftp-sync/internal/sftp"
)

// DryRunFile describes one file included in a dry-run sample.
type DryRunFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// DryRunClient is the SFTP behavior needed by a dry run.
type DryRunClient interface {
	Connect() error
	Walk(ctx context.Context, remotePath string) (sftpclient.WalkResult, error)
	Close()
}

// DryRunClientFactory creates a client for a dry run.
type DryRunClientFactory func(cfg *config.Config) DryRunClient

// DryRunResult summarizes a dry run without changing the local destination.
type DryRunResult struct {
	Connected           bool         `json:"connected"`
	RemoteFiles         int          `json:"remote_files"`
	EligibleFiles       int          `json:"eligible_files"`
	ExcludedFiles       int          `json:"excluded_files"`
	EligibleBytes       int64        `json:"eligible_bytes"`
	Sample              []DryRunFile `json:"sample"`
	DestinationPath     string       `json:"destination_path"`
	DestinationWritable bool         `json:"destination_writable"`
	FreeBytes           uint64       `json:"free_bytes"`
	FreeSpaceKnown      bool         `json:"free_space_known"`
	FreeSpaceSufficient bool         `json:"free_space_sufficient"`
	Warnings            []string     `json:"warnings"`
	Error               string       `json:"error"`
}

// OK reports whether the dry run completed without an error.
func (r DryRunResult) OK() bool { return r.Error == "" }

// DryRunner performs dry-run scans using an injectable client factory.
type DryRunner struct {
	newClient DryRunClientFactory
}

// NewDryRunner returns a dry runner that uses real SFTP clients.
func NewDryRunner() *DryRunner {
	return &DryRunner{newClient: func(cfg *config.Config) DryRunClient {
		return sftpclient.New(cfg)
	}}
}

// DryRun scans the remote files and checks the destination without writing to it.
func (d *DryRunner) DryRun(ctx context.Context, cfg *config.Config) DryRunResult {
	result := DryRunResult{
		Sample:   []DryRunFile{},
		Warnings: []string{},
	}
	if cfg == nil {
		result.Error = "config is nil"
		return result
	}

	if d == nil || d.newClient == nil {
		d = NewDryRunner()
	}
	client := d.newClient(cfg)
	defer client.Close()

	if err := client.Connect(); err != nil {
		result.Error = fmt.Sprintf("connect: %v", err)
		return result
	}
	result.Connected = true

	walk, err := client.Walk(ctx, cfg.SFTP.RemotePath)
	if err != nil {
		result.Error = fmt.Sprintf("walk %s: %v", cfg.SFTP.RemotePath, err)
		return result
	}
	if !walk.Complete() {
		result.Warnings = append(result.Warnings, walk.Summary())
	}

	s := &Syncer{cfg: cfg}
	for _, f := range walk.Files {
		result.RemoteFiles++
		if !s.matchesFilter(f.Path) || !s.cfg.MatchesMTime(f.MTime) {
			result.ExcludedFiles++
			continue
		}
		result.EligibleFiles++
		result.EligibleBytes += f.Size
		if len(result.Sample) < 10 {
			result.Sample = append(result.Sample, DryRunFile{Path: f.Path, Size: f.Size})
		}
	}

	probeDir, writable, err := checkDestinationWritable(cfg.LocalPath)
	result.DestinationPath = cfg.LocalPath
	result.DestinationWritable = writable
	if err != nil {
		result.Error = err.Error()
		return result
	}

	if available, known := availableBytes(probeDir); known {
		result.FreeBytes = available
		result.FreeSpaceKnown = true
		result.FreeSpaceSufficient = result.EligibleBytes <= 0 || available >= uint64(result.EligibleBytes)
	} else {
		result.Warnings = append(result.Warnings, fmt.Sprintf("could not determine free space in %s", probeDir))
	}

	return result
}

// AvailableBytes reports the free space available to unprivileged users on the
// filesystem holding dir, and whether it could be determined.
func AvailableBytes(dir string) (uint64, bool) { return availableBytes(dir) }

// checkDestinationWritable finds the nearest existing ancestor without creating
// or modifying anything.
func checkDestinationWritable(path string) (probeDir string, writable bool, err error) {
	dir := filepath.Clean(path)
	for {
		info, statErr := os.Stat(dir)
		if statErr == nil {
			if !info.IsDir() {
				return "", false, fmt.Errorf("local destination %s is not a directory", path)
			}
			if (info.Mode().Perm() & 0o222) == 0 {
				return dir, false, fmt.Errorf("local destination %s is not writable", path)
			}
			return dir, true, nil
		}
		if !os.IsNotExist(statErr) {
			return "", false, fmt.Errorf("check local destination %s: %w", path, statErr)
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false, fmt.Errorf("local destination %s has no existing ancestor", path)
		}
		dir = parent
	}
}

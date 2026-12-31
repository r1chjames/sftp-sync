package syncer

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/r1chjames/sftp-sync/internal/config"
	sftpclient "github.com/r1chjames/sftp-sync/internal/sftp"
	"github.com/r1chjames/sftp-sync/internal/state"
)

func dateRangeTestFiles() []sftpclient.RemoteFile {
	return []sftpclient.RemoteFile{
		{Path: "/photos/before.jpg", MTime: time.Date(2023, time.December, 31, 23, 59, 59, 0, time.UTC), Size: 1},
		{Path: "/photos/since.jpg", MTime: time.Date(2024, time.January, 1, 0, 0, 0, 0, time.UTC), Size: 2},
		{Path: "/photos/inside.jpg", MTime: time.Date(2024, time.January, 15, 12, 0, 0, 0, time.UTC), Size: 3},
		{Path: "/photos/until.jpg", MTime: time.Date(2024, time.January, 31, 23, 59, 59, 999999999, time.UTC), Size: 4},
		{Path: "/photos/after.jpg", MTime: time.Date(2024, time.February, 1, 0, 0, 0, 0, time.UTC), Size: 5},
	}
}

func dateRangeTestConfig(localPath string) *config.Config {
	return &config.Config{
		LocalPath: localPath,
		SFTP:      config.SFTPConfig{RemotePath: "/photos"},
		Sync: config.SyncConfig{
			Since: "2024-01-01",
			Until: "2024-01-31",
		},
	}
}

func TestDryRunDateRangeClassification(t *testing.T) {
	files := dateRangeTestFiles()
	client := &fake{walkResult: sftpclient.WalkResult{Files: files}}

	result := newFakeDryRunner(client).DryRun(context.Background(), dateRangeTestConfig(t.TempDir()))

	if !result.OK() {
		t.Fatalf("DryRun() error = %q, want success", result.Error)
	}
	if result.RemoteFiles != 5 {
		t.Errorf("RemoteFiles = %d, want 5", result.RemoteFiles)
	}
	if result.EligibleFiles != 3 {
		t.Errorf("EligibleFiles = %d, want 3", result.EligibleFiles)
	}
	if result.ExcludedFiles != 2 {
		t.Errorf("ExcludedFiles = %d, want 2", result.ExcludedFiles)
	}
	if result.RemoteFiles != result.EligibleFiles+result.ExcludedFiles {
		t.Errorf("RemoteFiles = %d, want EligibleFiles + ExcludedFiles = %d", result.RemoteFiles, result.EligibleFiles+result.ExcludedFiles)
	}
	if result.EligibleBytes != 9 {
		t.Errorf("EligibleBytes = %d, want 9", result.EligibleBytes)
	}
	wantSample := []string{"/photos/since.jpg", "/photos/inside.jpg", "/photos/until.jpg"}
	if len(result.Sample) != len(wantSample) {
		t.Fatalf("len(Sample) = %d, want %d", len(result.Sample), len(wantSample))
	}
	for i, want := range wantSample {
		if result.Sample[i].Path != want {
			t.Errorf("Sample[%d].Path = %q, want %q", i, result.Sample[i].Path, want)
		}
	}
}

func TestSelectForDownloadDateRange(t *testing.T) {
	localPath := t.TempDir()
	// A matching local file would normally be adopted. Date-excluded files must
	// be skipped before that check so they cannot be adopted or downloaded.
	for name, content := range map[string]string{"before.jpg": "x", "after.jpg": "xxxxx"} {
		if err := os.WriteFile(filepath.Join(localPath, name), []byte(content), 0o644); err != nil {
			t.Fatalf("write local %s: %v", name, err)
		}
	}

	s := &Syncer{cfg: dateRangeTestConfig(localPath)}
	s.manifest = &state.Manifest{Entries: map[string]state.Entry{}}

	eligible, downloads := s.selectForDownload(context.Background(), dateRangeTestFiles())

	if eligible != 3 {
		t.Errorf("eligible = %d, want 3", eligible)
	}
	if len(downloads) != 3 {
		t.Fatalf("len(downloads) = %d, want 3: %+v", len(downloads), downloads)
	}
	for i, want := range []string{"/photos/since.jpg", "/photos/inside.jpg", "/photos/until.jpg"} {
		if downloads[i].Path != want {
			t.Errorf("downloads[%d].Path = %q, want %q", i, downloads[i].Path, want)
		}
	}
	for _, path := range []string{"/photos/before.jpg", "/photos/after.jpg"} {
		if _, ok := s.manifest.Get(path); ok {
			t.Errorf("date-excluded file %s was adopted into the manifest", path)
		}
	}
}

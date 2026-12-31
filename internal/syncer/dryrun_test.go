package syncer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/r1chjames/sftp-sync/internal/config"
	sftpclient "github.com/r1chjames/sftp-sync/internal/sftp"
)

type fake struct {
	connectErr error
	walkResult sftpclient.WalkResult
	walkErr    error
	connected  bool
	walked     bool
	closed     bool
}

func (f *fake) Connect() error {
	if f.connectErr != nil {
		return f.connectErr
	}
	f.connected = true
	return nil
}

func (f *fake) Walk(context.Context, string) (sftpclient.WalkResult, error) {
	f.walked = true
	return f.walkResult, f.walkErr
}

func (f *fake) Close() {
	f.closed = true
}

func newFakeDryRunner(c *fake) *DryRunner {
	return &DryRunner{newClient: func(*config.Config) DryRunClient { return c }}
}

func dryRunConfig(localPath string) *config.Config {
	return &config.Config{
		SFTP: config.SFTPConfig{
			Host:       "example.com",
			User:       "user",
			RemotePath: "/remote",
		},
		LocalPath: localPath,
		Sync: config.SyncConfig{
			Extensions: []string{".jpg", ".png"},
		},
	}
}

func TestDryRunFiltersFilesAndCapsSample(t *testing.T) {
	names := []string{
		"IMG_01.jpg", "IMG_02.jpg", "IMG_03.jpg", "IMG_04.jpg",
		"IMG_05.jpg", "IMG_06.jpg", "IMG_07.jpg", "IMG_08.jpg",
		"IMG_09.jpg", "IMG_10.jpg", "IMG_11.jpg", "IMG_12.jpg",
	}
	walk := sftpclient.WalkResult{Files: []sftpclient.RemoteFile{
		{Path: "/remote/notes.txt", Size: 1000},
	}}
	for i, name := range names {
		walk.Files = append(walk.Files, sftpclient.RemoteFile{
			Path: "/remote/" + name,
			Size: int64((i + 1) * 10),
		})
	}
	walk.Files = append(walk.Files,
		sftpclient.RemoteFile{Path: "/remote/image.png", Size: 5},
		sftpclient.RemoteFile{Path: "/remote/more.txt", Size: 1000},
	)

	fakeClient := &fake{walkResult: walk}
	result := newFakeDryRunner(fakeClient).DryRun(context.Background(), dryRunConfig(t.TempDir()))

	if !result.OK() {
		t.Fatalf("DryRun() error = %q, want success", result.Error)
	}
	if result.RemoteFiles != 15 {
		t.Errorf("RemoteFiles = %d, want 15", result.RemoteFiles)
	}
	if result.EligibleFiles != 13 {
		t.Errorf("EligibleFiles = %d, want 13", result.EligibleFiles)
	}
	if result.ExcludedFiles != 2 {
		t.Errorf("ExcludedFiles = %d, want 2", result.ExcludedFiles)
	}
	if result.RemoteFiles != result.EligibleFiles+result.ExcludedFiles {
		t.Errorf("RemoteFiles = %d, want EligibleFiles + ExcludedFiles = %d", result.RemoteFiles, result.EligibleFiles+result.ExcludedFiles)
	}
	if result.EligibleBytes != 785 {
		t.Errorf("EligibleBytes = %d, want 785", result.EligibleBytes)
	}
	if len(result.Sample) != 10 {
		t.Fatalf("len(Sample) = %d, want 10", len(result.Sample))
	}
	if got, want := result.Sample[0].Path, "/remote/IMG_01.jpg"; got != want {
		t.Errorf("Sample[0].Path = %q, want first eligible path %q", got, want)
	}
	if got, want := result.Sample[0].Size, int64(10); got != want {
		t.Errorf("Sample[0].Size = %d, want %d", got, want)
	}
}

func TestDryRunCountsExcludedGlobMatches(t *testing.T) {
	walk := sftpclient.WalkResult{Files: []sftpclient.RemoteFile{
		{Path: "/photos/@eaDir/thumb.jpg", Size: 100},
		{Path: "/photos/2025/keep.jpg", Size: 50},
		{Path: "/photos/2025/notes.txt", Size: 25},
	}}
	cfg := dryRunConfig(t.TempDir())
	cfg.SFTP.RemotePath = "/photos"
	cfg.Sync = config.SyncConfig{
		Include:    []string{"**"},
		Exclude:    []string{"@eaDir/**"},
		Extensions: []string{".jpg"},
	}

	result := newFakeDryRunner(&fake{walkResult: walk}).DryRun(context.Background(), cfg)

	if !result.OK() {
		t.Fatalf("DryRun() error = %q, want success", result.Error)
	}
	if result.RemoteFiles != 3 {
		t.Errorf("RemoteFiles = %d, want 3", result.RemoteFiles)
	}
	if result.EligibleFiles != 1 {
		t.Errorf("EligibleFiles = %d, want 1", result.EligibleFiles)
	}
	if result.ExcludedFiles != 2 {
		t.Errorf("ExcludedFiles = %d, want 2", result.ExcludedFiles)
	}
	if result.EligibleBytes != 50 {
		t.Errorf("EligibleBytes = %d, want 50", result.EligibleBytes)
	}
	if result.RemoteFiles != result.EligibleFiles+result.ExcludedFiles {
		t.Errorf("RemoteFiles = %d, want EligibleFiles + ExcludedFiles = %d", result.RemoteFiles, result.EligibleFiles+result.ExcludedFiles)
	}
	if len(result.Sample) != 1 {
		t.Fatalf("len(Sample) = %d, want 1", len(result.Sample))
	}
	if got, want := result.Sample[0].Path, "/photos/2025/keep.jpg"; got != want {
		t.Errorf("Sample[0].Path = %q, want %q", got, want)
	}
}

func TestDryRunWarnsAboutPartialWalk(t *testing.T) {
	fakeClient := &fake{walkResult: sftpclient.WalkResult{
		Files: []sftpclient.RemoteFile{{Path: "/remote/photo.jpg", Size: 10}},
		Failures: []sftpclient.WalkFailure{{
			Path: "/remote/secret",
			Err:  errors.New("permission denied"),
		}},
		FailureCount: 1,
	}}

	result := newFakeDryRunner(fakeClient).DryRun(context.Background(), dryRunConfig(t.TempDir()))

	if !result.OK() {
		t.Fatalf("DryRun() error = %q, want a warning rather than failure", result.Error)
	}
	if len(result.Warnings) != 1 {
		t.Fatalf("len(Warnings) = %d, want 1: %v", len(result.Warnings), result.Warnings)
	}
	if !strings.Contains(result.Warnings[0], "remote scan incomplete") {
		t.Errorf("warning = %q, want it to report an incomplete scan", result.Warnings[0])
	}
	if !strings.Contains(result.Warnings[0], "/remote/secret") {
		t.Errorf("warning = %q, want it to name the failed path", result.Warnings[0])
	}
}

func TestDryRunDoesNotWriteToLocalPath(t *testing.T) {
	t.Run("nonexistent nested path", func(t *testing.T) {
		base := t.TempDir()
		local := filepath.Join(base, "new", "dest")

		result := newFakeDryRunner(&fake{}).DryRun(context.Background(), dryRunConfig(local))

		if _, err := os.Stat(local); !os.IsNotExist(err) {
			t.Errorf("os.Stat(local) error = %v, want IsNotExist", err)
		}
		entries, err := os.ReadDir(base)
		if err != nil {
			t.Fatalf("os.ReadDir(base): %v", err)
		}
		if len(entries) != 0 {
			t.Errorf("base contains %d entries, want 0", len(entries))
		}
		if !result.DestinationWritable {
			t.Error("DestinationWritable = false, want true")
		}
		if !result.OK() {
			t.Errorf("DryRun() error = %q, want success", result.Error)
		}
	})

	t.Run("existing empty directory", func(t *testing.T) {
		dir := t.TempDir()

		result := newFakeDryRunner(&fake{}).DryRun(context.Background(), dryRunConfig(dir))

		if !result.OK() {
			t.Fatalf("DryRun() error = %q, want success", result.Error)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("os.ReadDir(dir): %v", err)
		}
		if len(entries) != 0 {
			t.Errorf("destination contains %d entries, want 0", len(entries))
		}
	})
}

func TestDryRunConnectFailure(t *testing.T) {
	fakeClient := &fake{connectErr: errors.New("host key MISMATCH")}

	result := newFakeDryRunner(fakeClient).DryRun(context.Background(), dryRunConfig(t.TempDir()))

	if result.Connected {
		t.Error("Connected = true, want false")
	}
	if result.OK() {
		t.Error("OK() = true, want false")
	}
	if !strings.Contains(result.Error, "connect") || !strings.Contains(result.Error, "MISMATCH") {
		t.Errorf("Error = %q, want it to contain connect and MISMATCH", result.Error)
	}
	if fakeClient.walked {
		t.Error("Walk was called after a connect failure")
	}
	if !fakeClient.closed {
		t.Error("Close was not called")
	}
}

func TestDryRunDestinationNotWritable(t *testing.T) {
	t.Run("regular file", func(t *testing.T) {
		local := filepath.Join(t.TempDir(), "destination")
		if err := os.WriteFile(local, []byte("keep"), 0o644); err != nil {
			t.Fatalf("os.WriteFile: %v", err)
		}

		result := newFakeDryRunner(&fake{}).DryRun(context.Background(), dryRunConfig(local))

		if result.DestinationWritable {
			t.Error("DestinationWritable = true, want false")
		}
		if result.OK() {
			t.Error("OK() = true, want false")
		}
		if !strings.Contains(result.Error, "not a directory") {
			t.Errorf("Error = %q, want it to contain not a directory", result.Error)
		}
	})

	t.Run("read-only directory", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatalf("os.Chmod: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

		result := newFakeDryRunner(&fake{}).DryRun(context.Background(), dryRunConfig(dir))

		if result.DestinationWritable {
			t.Error("DestinationWritable = true, want false")
		}
		if result.OK() {
			t.Error("OK() = true, want false")
		}
		if !strings.Contains(result.Error, "not writable") {
			t.Errorf("Error = %q, want it to contain not writable", result.Error)
		}
	})

	t.Run("nested path under read-only parent", func(t *testing.T) {
		base := t.TempDir()
		if err := os.Chmod(base, 0o555); err != nil {
			t.Fatalf("os.Chmod: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(base, 0o755) })
		local := filepath.Join(base, "new", "dest")

		result := newFakeDryRunner(&fake{}).DryRun(context.Background(), dryRunConfig(local))

		if result.DestinationWritable {
			t.Error("DestinationWritable = true, want false")
		}
		if result.OK() {
			t.Error("OK() = true, want false")
		}
		if !strings.Contains(result.Error, "not writable") {
			t.Errorf("Error = %q, want it to contain not writable", result.Error)
		}
	})
}

func TestDryRunWalkError(t *testing.T) {
	fakeClient := &fake{walkErr: errors.New("unreadable: no such file")}

	result := newFakeDryRunner(fakeClient).DryRun(context.Background(), dryRunConfig(t.TempDir()))

	if !result.Connected {
		t.Error("Connected = false, want true")
	}
	if result.OK() {
		t.Error("OK() = true, want false")
	}
	if !strings.Contains(result.Error, "walk /remote") || !strings.Contains(result.Error, "unreadable") {
		t.Errorf("Error = %q, want it to contain walk /remote and unreadable", result.Error)
	}
}

func TestDryRunFreeSpace(t *testing.T) {
	fakeClient := &fake{walkResult: sftpclient.WalkResult{
		Files: []sftpclient.RemoteFile{{Path: "/remote/photo.jpg", Size: 5}},
	}}

	result := newFakeDryRunner(fakeClient).DryRun(context.Background(), dryRunConfig(t.TempDir()))

	if !result.OK() {
		t.Fatalf("DryRun() error = %q, want success", result.Error)
	}
	hasFreeSpaceWarning := false
	for _, warning := range result.Warnings {
		if strings.Contains(warning, "free space") {
			hasFreeSpaceWarning = true
		}
	}

	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		if !result.FreeSpaceKnown {
			t.Error("FreeSpaceKnown = false, want true")
		}
		if result.FreeBytes <= 0 {
			t.Errorf("FreeBytes = %d, want > 0", result.FreeBytes)
		}
		if !result.FreeSpaceSufficient {
			t.Error("FreeSpaceSufficient = false, want true for 5 eligible bytes")
		}
		if hasFreeSpaceWarning {
			t.Errorf("Warnings = %v, want no free space warning", result.Warnings)
		}
		return
	}

	if !hasFreeSpaceWarning {
		t.Errorf("Warnings = %v, want a free space warning on %s", result.Warnings, runtime.GOOS)
	}
}

func TestDryRunNilConfig(t *testing.T) {
	result := (&DryRunner{}).DryRun(context.Background(), nil)

	if result.OK() {
		t.Error("OK() = true, want false")
	}
	if !strings.Contains(result.Error, "config is nil") {
		t.Errorf("Error = %q, want it to contain config is nil", result.Error)
	}
}

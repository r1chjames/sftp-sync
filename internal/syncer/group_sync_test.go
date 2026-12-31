package syncer

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r1chjames/sftp-sync/internal/config"
	sftpclient "github.com/r1chjames/sftp-sync/internal/sftp"
	"github.com/r1chjames/sftp-sync/internal/state"
)

var groupTestMTime = time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)

type fakeSFTP struct {
	walk       []sftpclient.RemoteFile
	content    map[string]string
	onDownload func(remotePath string)
}

func (f *fakeSFTP) EnsureConnected() error { return nil }

func (f *fakeSFTP) Walk(ctx context.Context, remotePath string) (sftpclient.WalkResult, error) {
	return sftpclient.WalkResult{Files: f.walk}, nil
}

func (f *fakeSFTP) DownloadTempProgress(remotePath, stagingDir string, progress func(copied int64) error) (string, error) {
	data, ok := f.content[remotePath]
	if !ok {
		return "", fmt.Errorf("no scripted content for %s", remotePath)
	}
	tmp, err := os.CreateTemp(stagingDir, sftpclient.StagingPrefix+"*")
	if err != nil {
		return "", err
	}
	cleanup := func(err error) (string, error) {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	if _, err := tmp.Write([]byte(data)); err != nil {
		return cleanup(err)
	}
	if progress != nil {
		if err := progress(int64(len(data))); err != nil {
			return cleanup(err)
		}
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	if f.onDownload != nil {
		f.onDownload(remotePath)
	}
	return tmp.Name(), nil
}

func (f *fakeSFTP) HashRemote(ctx context.Context, remotePath string) (string, error) {
	data, ok := f.content[remotePath]
	if !ok {
		return "", fmt.Errorf("no scripted content for %s", remotePath)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(data))), nil
}

func (f *fakeSFTP) MarkStale() {}
func (f *fakeSFTP) Close()     {}

func newGroupSyncer(t *testing.T, group *bool) (*Syncer, *fakeSFTP) {
	t.Helper()
	cfg := &config.Config{
		LocalPath: t.TempDir(),
		SFTP:      config.SFTPConfig{RemotePath: "/photos"},
		StatePath: filepath.Join(t.TempDir(), "manifest.json"),
		Sync: config.SyncConfig{
			Interval:        time.Hour,
			Workers:         1,
			FolderStructure: "year_month_day",
			Verify:          config.VerifySize,
			MaxAttempts:     3,
			GroupSidecars:   group,
		},
	}
	s := New(cfg)
	f := &fakeSFTP{content: make(map[string]string)}
	s.client = f
	s.hashRemote = f.HashRemote
	m, err := state.Load(s.cfg.StatePath)
	if err != nil {
		t.Fatalf("state.Load: %v", err)
	}
	s.manifest = m
	return s, f
}

func addGroupRemoteFile(t *testing.T, f *fakeSFTP, remotePath, content string) {
	t.Helper()
	if f.content == nil {
		f.content = make(map[string]string)
	}
	f.content[remotePath] = content
	f.walk = append(f.walk, sftpclient.RemoteFile{
		Path:  remotePath,
		MTime: groupTestMTime,
		Size:  int64(len(content)),
	})
}

func assertNoStagingFiles(t *testing.T, root string) {
	t.Helper()
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && strings.HasPrefix(info.Name(), sftpclient.StagingPrefix) {
			t.Errorf("staging file left behind: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
}

func filesIn(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return files
}

func assertManifestDestination(t *testing.T, s *Syncer, remotePath, wantLocal string) {
	t.Helper()
	entry, ok := s.manifest.Get(remotePath)
	if !ok {
		t.Fatalf("manifest missing %s", remotePath)
	}
	if entry.LocalPath != wantLocal {
		t.Fatalf("manifest local path for %s = %q, want %q", remotePath, entry.LocalPath, wantLocal)
	}
	if !entry.MTime.Equal(groupTestMTime) {
		t.Fatalf("manifest mtime for %s = %v, want %v", remotePath, entry.MTime, groupTestMTime)
	}
}

func assertFileContent(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(data) != want {
		t.Fatalf("content of %s = %q, want %q", path, data, want)
	}
}

// buildJPEGWithEXIF is copied from internal/exif/exif_test.go: a minimal JPEG
// carrying DateTimeOriginal in an APP1 EXIF segment.
func buildJPEGWithEXIF(dateTime string) []byte {
	var buf []byte

	buf = append(buf, 0xFF, 0xD8)

	app1Start := len(buf)
	buf = append(buf, 0xFF, 0xE1, 0x00, 0x00)
	buf = append(buf, []byte("Exif\x00\x00")...)

	tiffStart := len(buf)
	buf = append(buf, 0x49, 0x49, 0x2A, 0x00)
	buf = append(buf, 0x08, 0x00, 0x00, 0x00)

	ifdStart := len(buf)
	buf = append(buf, 0x01, 0x00)

	buf = append(buf, 0x03, 0x90)
	buf = append(buf, 0x02, 0x00)
	count := uint32(len(dateTime) + 1)
	var countBytes [4]byte
	binary.LittleEndian.PutUint32(countBytes[:], count)
	buf = append(buf, countBytes[:]...)
	stringOffset := uint32((ifdStart + 18) - tiffStart)
	var offsetBytes [4]byte
	binary.LittleEndian.PutUint32(offsetBytes[:], stringOffset)
	buf = append(buf, offsetBytes[:]...)

	buf = append(buf, 0x00, 0x00, 0x00, 0x00)
	buf = append(buf, []byte(dateTime)...)
	buf = append(buf, 0x00)

	app1Len := len(buf) - app1Start - 2
	buf[app1Start+2] = byte(app1Len >> 8)
	buf[app1Start+3] = byte(app1Len & 0xFF)

	buf = append(buf, 0xFF, 0xD9)
	return buf
}

func TestGroupSyncRAWAndJPEGLandInSharedDateFolder(t *testing.T) {
	group := true
	s, f := newGroupSyncer(t, &group)
	jpeg := string(buildJPEGWithEXIF("2024:06:15 14:30:00"))
	addGroupRemoteFile(t, f, "/photos/IMG_1234.CR3", "raw")
	addGroupRemoteFile(t, f, "/photos/IMG_1234.JPG", jpeg)

	if err := s.sync(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}

	dir := filepath.Join(s.cfg.LocalPath, "2024", "06", "15")
	rawPath := filepath.Join(dir, "IMG_1234.CR3")
	jpgPath := filepath.Join(dir, "IMG_1234.JPG")
	assertFileContent(t, rawPath, "raw")
	assertFileContent(t, jpgPath, jpeg)
	assertManifestDestination(t, s, "/photos/IMG_1234.CR3", rawPath)
	assertManifestDestination(t, s, "/photos/IMG_1234.JPG", jpgPath)
	if files := filesIn(t, s.cfg.LocalPath); len(files) != 2 {
		t.Fatalf("local files = %v, want exactly the two grouped files", files)
	}
	assertNoStagingFiles(t, s.cfg.LocalPath)
}

func TestGroupSyncLivePhotoAndSidecarLandInSharedDateFolder(t *testing.T) {
	group := true
	s, f := newGroupSyncer(t, &group)
	heic := string(buildJPEGWithEXIF("2024:06:15 14:30:00"))
	addGroupRemoteFile(t, f, "/photos/IMG_1234.HEIC", heic)
	addGroupRemoteFile(t, f, "/photos/IMG_1234.MOV", "mov")
	addGroupRemoteFile(t, f, "/photos/IMG_1234.XMP", "xmp")

	if err := s.sync(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}

	dir := filepath.Join(s.cfg.LocalPath, "2024", "06", "15")
	for name, content := range map[string]string{
		"IMG_1234.HEIC": heic,
		"IMG_1234.MOV":  "mov",
		"IMG_1234.XMP":  "xmp",
	} {
		path := filepath.Join(dir, name)
		assertFileContent(t, path, content)
		assertManifestDestination(t, s, "/photos/"+name, path)
	}
	if files := filesIn(t, s.cfg.LocalPath); len(files) != 3 {
		t.Fatalf("local files = %v, want exactly the three grouped files", files)
	}
	assertNoStagingFiles(t, s.cfg.LocalPath)
}

func TestGroupSyncKeepsRecordedDestinationsForAlreadySplitManifest(t *testing.T) {
	group := true
	s, f := newGroupSyncer(t, &group)
	oldMTime := time.Date(2024, 6, 14, 12, 0, 0, 0, time.UTC)
	oldRaw := filepath.Join(s.cfg.LocalPath, "old", "IMG_1234.CR3")
	oldJPG := filepath.Join(s.cfg.LocalPath, "legacy", "IMG_1234.JPG")
	writeFile(t, oldRaw, "old raw")
	writeFile(t, oldJPG, "old jpg")
	s.manifest.Set("/photos/IMG_1234.CR3", state.Entry{
		MTime:     oldMTime,
		Size:      1,
		LocalPath: oldRaw,
	})
	s.manifest.Set("/photos/IMG_1234.JPG", state.Entry{
		MTime:     oldMTime,
		Size:      1,
		LocalPath: oldJPG,
	})
	jpeg := string(buildJPEGWithEXIF("2024:06:15 14:30:00"))
	addGroupRemoteFile(t, f, "/photos/IMG_1234.CR3", "raw")
	addGroupRemoteFile(t, f, "/photos/IMG_1234.JPG", jpeg)

	if err := s.sync(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}

	assertFileContent(t, oldRaw, "raw")
	assertFileContent(t, oldJPG, jpeg)
	assertManifestDestination(t, s, "/photos/IMG_1234.CR3", oldRaw)
	assertManifestDestination(t, s, "/photos/IMG_1234.JPG", oldJPG)
	dateDir := filepath.Join(s.cfg.LocalPath, "2024", "06", "15")
	if _, err := os.Stat(dateDir); !os.IsNotExist(err) {
		t.Fatalf("date folder %s exists (err=%v), want nothing created there", dateDir, err)
	}
	assertNoStagingFiles(t, s.cfg.LocalPath)
}

func TestGroupSyncPauseOrCancelMidGroupLeavesNoPartialState(t *testing.T) {
	cases := []struct {
		name      string
		interrupt func(s *Syncer, cancel context.CancelFunc)
		wantErr   error
	}{
		{
			name:      "pause",
			interrupt: func(s *Syncer, cancel context.CancelFunc) { s.Pause() },
			wantErr:   errBatchPaused,
		},
		{
			name:      "cancel",
			interrupt: func(s *Syncer, cancel context.CancelFunc) { cancel() },
			wantErr:   context.Canceled,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			group := true
			s, f := newGroupSyncer(t, &group)
			jpeg := string(buildJPEGWithEXIF("2024:06:15 14:30:00"))
			addGroupRemoteFile(t, f, "/photos/IMG_1234.CR3", "raw")
			addGroupRemoteFile(t, f, "/photos/IMG_1234.JPG", jpeg)

			ctx := context.Background()
			var cancel context.CancelFunc
			if tc.name == "cancel" {
				ctx, cancel = context.WithCancel(ctx)
				defer cancel()
			} else {
				cancel = func() {}
			}

			f.onDownload = func(remotePath string) {
				tc.interrupt(s, cancel)
			}

			err := s.sync(ctx)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("sync error = %v, want errors.Is(_, %v)", err, tc.wantErr)
			}
			if files := filesIn(t, s.cfg.LocalPath); len(files) != 0 {
				t.Fatalf("local files after interruption = %v, want none", files)
			}
			assertNoStagingFiles(t, s.cfg.LocalPath)
			if len(s.manifest.Entries) != 0 {
				t.Fatalf("manifest entries after interruption = %v, want none", s.manifest.Entries)
			}
			st := s.Status()
			if st.Failed != 0 {
				t.Fatalf("status.Failed = %d, want 0", st.Failed)
			}
			if st.BytesCompleted != 0 {
				t.Fatalf("status.BytesCompleted = %d, want 0", st.BytesCompleted)
			}

			f.onDownload = nil
			if tc.name == "pause" {
				s.Resume()
			} else {
				ctx = context.Background()
			}
			if err := s.sync(ctx); err != nil {
				t.Fatalf("sync after %s: %v", tc.name, err)
			}

			dir := filepath.Join(s.cfg.LocalPath, "2024", "06", "15")
			rawPath := filepath.Join(dir, "IMG_1234.CR3")
			jpgPath := filepath.Join(dir, "IMG_1234.JPG")
			assertFileContent(t, rawPath, "raw")
			assertFileContent(t, jpgPath, jpeg)
			assertManifestDestination(t, s, "/photos/IMG_1234.CR3", rawPath)
			assertManifestDestination(t, s, "/photos/IMG_1234.JPG", jpgPath)
			assertNoStagingFiles(t, s.cfg.LocalPath)
		})
	}
}

func TestGroupSyncDisabledFallsBackToPerFileDestinations(t *testing.T) {
	group := false
	s, f := newGroupSyncer(t, &group)
	jpeg := string(buildJPEGWithEXIF("2024:06:15 14:30:00"))
	addGroupRemoteFile(t, f, "/photos/IMG_1234.JPG", jpeg)
	addGroupRemoteFile(t, f, "/photos/IMG_1234.CR3", "raw")

	if err := s.sync(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}

	jpgPath := filepath.Join(s.cfg.LocalPath, "2024", "06", "15", "IMG_1234.JPG")
	rawPath := filepath.Join(s.cfg.LocalPath, "IMG_1234.CR3")
	assertFileContent(t, jpgPath, jpeg)
	assertFileContent(t, rawPath, "raw")
	assertManifestDestination(t, s, "/photos/IMG_1234.JPG", jpgPath)
	assertManifestDestination(t, s, "/photos/IMG_1234.CR3", rawPath)
	assertNoStagingFiles(t, s.cfg.LocalPath)
}

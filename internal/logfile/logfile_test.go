package logfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotateIfOversizeMissing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "missing.log")
	if err := RotateIfOversize(path, 100); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected missing file to stay missing, got err=%v", err)
	}
}

func TestRotateIfOversizeUnderCap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "small.log")
	writeFile(t, path, 99)

	if err := RotateIfOversize(path, 100); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected original file to remain: %v", err)
	}
	if _, err := os.Stat(path + ".1"); !os.IsNotExist(err) {
		t.Fatalf("expected no backup, got err=%v", err)
	}
}

func TestRotateIfOversizeAtCap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "atcap.log")
	writeFile(t, path, 100)

	if err := RotateIfOversize(path, 100); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected log to be rotated away, got err=%v", err)
	}
	if data, err := os.ReadFile(path + ".1"); err != nil || len(data) != 100 {
		t.Fatalf("expected backup with 100 bytes, data=%d err=%v", len(data), err)
	}
}

func TestRotateIfOversizeReplacesExistingBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.log")
	writeFile(t, path, 200)
	if err := os.WriteFile(path+".1", []byte("old backup"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := RotateIfOversize(path, 100); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	data, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 200 || strings.Contains(string(data), "old backup") {
		t.Fatalf("expected backup to be replaced with 200-byte log, got len=%d", len(data))
	}
}

func TestOpenCreatesParentAndRotates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "logs", "sftpsyncd.log")

	f, err := Open(path, 100)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	if _, err := f.Write([]byte(strings.Repeat("a", 100))); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	f, err = Open(path, 100)
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	if _, err := f.Write([]byte("new")); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	backup, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if len(backup) != 100 {
		t.Fatalf("expected 100-byte backup, got %d", len(backup))
	}
	cur, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(cur) != "new" {
		t.Fatalf("expected new file to contain only new data, got %q", cur)
	}
}

func writeFile(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.Repeat("x", size)), 0644); err != nil {
		t.Fatal(err)
	}
}

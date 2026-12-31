package logfile

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRunLastNLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tail.log")
	if err := os.WriteFile(path, []byte("one\ntwo\nthree\nfour"), 0644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := Run(context.Background(), Options{Path: path, Lines: 2, Out: &out}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got, want := out.String(), "three\nfour\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

func TestRunMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.log")
	err := Run(context.Background(), Options{Path: path, Lines: 1, Out: &bytes.Buffer{}})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Run error = %v, want os.ErrNotExist", err)
	}
}

func TestRunFiltersJobIDs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tail.log")
	content := strings.Join([]string{
		`{"job_id":"abc"}`,
		`job_id=abc started`,
		`job abc finished`,
		`{"job_id":"other"}`,
		`job_id=abc123 started`,
		`job abc123 finished`,
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := Run(context.Background(), Options{Path: path, JobID: "abc", Lines: 10, Out: &out}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := "{\"job_id\":\"abc\"}\njob_id=abc started\njob abc finished\n"
	if got := out.String(); got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

type notifyWriter struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	ready     chan struct{}
	readyOnce sync.Once
	seen      chan struct{}
	once      sync.Once
}

func (w *notifyWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.buf.Write(p)
	if strings.Contains(w.buf.String(), "initial line") {
		w.readyOnce.Do(func() { close(w.ready) })
	}
	if strings.Contains(w.buf.String(), "appended line") {
		w.once.Do(func() { close(w.seen) })
	}
	return n, err
}

func (w *notifyWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func TestRunFollowAppendsAndCancel(t *testing.T) {
	oldInterval := followInterval
	followInterval = 10 * time.Millisecond
	defer func() { followInterval = oldInterval }()

	path := filepath.Join(t.TempDir(), "tail.log")
	if err := os.WriteFile(path, []byte("initial line\n"), 0644); err != nil {
		t.Fatal(err)
	}

	out := &notifyWriter{ready: make(chan struct{}), seen: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{Path: path, Lines: 1, Follow: true, Out: out})
	}()

	select {
	case <-out.ready:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial line")
	}

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if _, err := f.WriteString("appended line\n"); err != nil {
		f.Close()
		cancel()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		cancel()
		t.Fatal(err)
	}

	select {
	case <-out.seen:
		cancel()
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("timed out waiting for appended line")
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v after cancel", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return within 2s after cancel")
	}
	if got := out.String(); !strings.Contains(got, "appended line\n") {
		t.Fatalf("output = %q, want appended line", got)
	}
}

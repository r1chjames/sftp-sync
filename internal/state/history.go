package state

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

const (
	OutcomeImported = "imported"
	OutcomeRenamed  = "renamed"
	OutcomeSkipped  = "skipped"
	OutcomeFailed   = "failed"

	DefaultMaxHistoryEntries       = 1000
	DefaultMaxHistoryBytes   int64 = 2 << 20
	DefaultHistoryPageSize         = 100
	MaxHistoryPageSize             = 500
)

var (
	ErrInvalidOutcome = errors.New("invalid history outcome")
	ErrInvalidCursor  = errors.New("invalid history cursor")
)

// ValidOutcome reports whether outcome is one of the known transfer outcomes.
func ValidOutcome(outcome string) bool {
	switch outcome {
	case OutcomeImported, OutcomeRenamed, OutcomeSkipped, OutcomeFailed:
		return true
	}
	return false
}

// HistoryEntry records the outcome of one file transfer.
type HistoryEntry struct {
	Time    time.Time `json:"time"`
	Path    string    `json:"path"`
	Outcome string    `json:"outcome"`
	Bytes   int64     `json:"bytes"`
	Detail  string    `json:"detail,omitempty"`
	Error   string    `json:"error,omitempty"`
}

// HistoryPage is a page of history entries ordered newest first.
type HistoryPage struct {
	Items      []HistoryEntry `json:"items"`
	NextCursor string         `json:"next_cursor,omitempty"`
}

// HistoryStore persists bounded JSONL transfer history.
type HistoryStore struct {
	path       string
	mu         sync.Mutex
	maxEntries int
	maxBytes   int64
}

// NewHistoryStore creates a history store at path using the default limits.
func NewHistoryStore(path string) *HistoryStore {
	return &HistoryStore{
		path:       path,
		maxEntries: DefaultMaxHistoryEntries,
		maxBytes:   DefaultMaxHistoryBytes,
	}
}

// Append adds entries to the history file and compacts it to the configured limits.
func (s *HistoryStore) Append(entries ...HistoryEntry) error {
	kept := make([]HistoryEntry, 0, len(entries))
	for _, e := range entries {
		if e.Path == "" && e.Outcome == "" {
			continue
		}
		kept = append(kept, e)
	}
	if len(kept) == 0 {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(s.path), 0755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, e := range kept {
		if err := enc.Encode(e); err != nil {
			return fmt.Errorf("encode: %w", err)
		}
	}

	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return fmt.Errorf("open history: %w", err)
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		return fmt.Errorf("write history: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close history: %w", err)
	}

	return s.compactLocked()
}

func (s *HistoryStore) compactLocked() error {
	data, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read history: %w", err)
	}
	info, err := os.Stat(s.path)
	if err != nil {
		return fmt.Errorf("stat history: %w", err)
	}

	lines := validHistoryLines(data)
	dropped := false
	if len(lines) > s.maxEntries {
		lines = lines[len(lines)-s.maxEntries:]
		dropped = true
	}

	total := int64(0)
	for _, line := range lines {
		total += int64(len(line)) + 1
	}
	if s.maxBytes > 0 {
		for total > s.maxBytes && len(lines) > 1 {
			total -= int64(len(lines[0])) + 1
			lines = lines[1:]
			dropped = true
		}
	}

	needCompact := dropped || total != info.Size()
	if !needCompact {
		return nil
	}

	var buf bytes.Buffer
	for _, line := range lines {
		buf.Write(line)
		buf.WriteByte('\n')
	}

	if err := os.MkdirAll(filepath.Dir(s.path), 0755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0644); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write temp history: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename history: %w", err)
	}
	return nil
}

func validHistoryLines(data []byte) [][]byte {
	var lines [][]byte
	for _, raw := range bytes.Split(data, []byte("\n")) {
		line := bytes.TrimRight(raw, "\r")
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var e HistoryEntry
		if err := json.Unmarshal(line, &e); err != nil {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

// Query returns a newest-first page of history entries, optionally filtered by outcome.
func (s *HistoryStore) Query(outcome string, limit int, cursor string) (HistoryPage, error) {
	if outcome != "" && !ValidOutcome(outcome) {
		return HistoryPage{}, fmt.Errorf("%w: %q", ErrInvalidOutcome, outcome)
	}
	if limit <= 0 {
		limit = DefaultHistoryPageSize
	}
	if limit > MaxHistoryPageSize {
		limit = MaxHistoryPageSize
	}

	offset := 0
	if cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil {
			return HistoryPage{}, fmt.Errorf("%w: %v", ErrInvalidCursor, err)
		}
		n, err := strconv.Atoi(string(raw))
		if err != nil || n < 0 {
			return HistoryPage{}, fmt.Errorf("%w: %q", ErrInvalidCursor, cursor)
		}
		offset = n
	}

	s.mu.Lock()
	data, err := os.ReadFile(s.path)
	s.mu.Unlock()
	if err != nil && !os.IsNotExist(err) {
		return HistoryPage{}, fmt.Errorf("read history: %w", err)
	}

	var entries []HistoryEntry
	if err == nil {
		for _, line := range validHistoryLines(data) {
			var e HistoryEntry
			if err := json.Unmarshal(line, &e); err != nil {
				continue
			}
			entries = append(entries, e)
		}
	}

	filtered := make([]HistoryEntry, 0, len(entries))
	for i := len(entries) - 1; i >= 0; i-- {
		if outcome != "" && entries[i].Outcome != outcome {
			continue
		}
		filtered = append(filtered, entries[i])
	}

	if offset > len(filtered) {
		offset = len(filtered)
	}
	end := offset + limit
	if end > len(filtered) {
		end = len(filtered)
	}

	page := HistoryPage{Items: append([]HistoryEntry{}, filtered[offset:end]...)}
	if end < len(filtered) {
		page.NextCursor = base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(end)))
	}
	return page, nil
}

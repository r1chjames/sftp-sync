package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixedHistoryTime(i int) time.Time {
	return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Add(time.Duration(i) * time.Minute)
}

func TestHistoryAppendPersistReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "deeper", "history.jsonl")

	entries := []HistoryEntry{
		{Time: fixedHistoryTime(0), Path: "/a/imported.jpg", Outcome: OutcomeImported, Bytes: 1024, Detail: "copied"},
		{Time: fixedHistoryTime(1), Path: "/a/renamed.jpg", Outcome: OutcomeRenamed, Bytes: 2048, Detail: "conflict resolved"},
		{Time: fixedHistoryTime(2), Path: "/a/skipped.jpg", Outcome: OutcomeSkipped, Bytes: 0},
		{Time: fixedHistoryTime(3), Path: "/a/failed.jpg", Outcome: OutcomeFailed, Bytes: 10, Error: "permission denied"},
	}

	store := NewHistoryStore(path)
	if err := store.Append(entries...); err != nil {
		t.Fatalf("Append: %v", err)
	}

	reopened := NewHistoryStore(path)
	page, err := reopened.Query("", 0, "")
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if page.NextCursor != "" {
		t.Fatalf("NextCursor = %q, want empty", page.NextCursor)
	}
	if len(page.Items) != len(entries) {
		t.Fatalf("got %d items, want %d", len(page.Items), len(entries))
	}

	// Newest first: entries reversed.
	for i, want := range entries {
		got := page.Items[len(entries)-1-i]
		if !got.Time.Equal(want.Time) || got.Path != want.Path || got.Outcome != want.Outcome ||
			got.Bytes != want.Bytes || got.Detail != want.Detail || got.Error != want.Error {
			t.Errorf("item[%d] = %+v, want %+v", i, got, want)
		}
	}

	// Empty detail/error must be omitted from JSON.
	encoded, err := json.Marshal(entries[2])
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if strings.Contains(string(encoded), "detail") || strings.Contains(string(encoded), "error") {
		t.Errorf("entry JSON = %s, want detail and error omitted when empty", encoded)
	}
}

func TestHistoryQueryMissingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "missing", "history.jsonl")

	store := NewHistoryStore(path)
	page, err := store.Query("", 0, "")
	if err != nil {
		t.Fatalf("Query on missing file: %v", err)
	}
	if page.Items == nil {
		t.Fatal("Items is nil, want non-nil empty slice")
	}
	if len(page.Items) != 0 {
		t.Fatalf("got %d items, want 0", len(page.Items))
	}

	encoded, err := json.Marshal(page)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !strings.Contains(string(encoded), `"items":[]`) {
		t.Errorf("page JSON = %s, want it to contain \"items\":[]", encoded)
	}
}

func TestValidOutcome(t *testing.T) {
	tests := []struct {
		outcome string
		want    bool
	}{
		{OutcomeImported, true},
		{OutcomeRenamed, true},
		{OutcomeSkipped, true},
		{OutcomeFailed, true},
		{"", false},
		{"deleted", false},
		{"IMPORTED", false},
	}
	for _, tc := range tests {
		if got := ValidOutcome(tc.outcome); got != tc.want {
			t.Errorf("ValidOutcome(%q) = %v, want %v", tc.outcome, got, tc.want)
		}
	}
}

func TestHistoryOutcomeFiltering(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "history.jsonl")

	entries := []HistoryEntry{
		{Time: fixedHistoryTime(0), Path: "a", Outcome: OutcomeImported, Bytes: 1},
		{Time: fixedHistoryTime(1), Path: "b", Outcome: OutcomeRenamed, Bytes: 2},
		{Time: fixedHistoryTime(2), Path: "c", Outcome: OutcomeSkipped, Bytes: 3},
		{Time: fixedHistoryTime(3), Path: "d", Outcome: OutcomeRenamed, Bytes: 4},
		{Time: fixedHistoryTime(4), Path: "e", Outcome: OutcomeFailed, Bytes: 5},
	}
	store := NewHistoryStore(path)
	if err := store.Append(entries...); err != nil {
		t.Fatalf("Append: %v", err)
	}

	page, err := store.Query(OutcomeRenamed, 0, "")
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("got %d renamed items, want 2", len(page.Items))
	}
	if page.Items[0].Path != "d" || page.Items[1].Path != "b" {
		t.Errorf("renamed paths = %q, %q, want d, b", page.Items[0].Path, page.Items[1].Path)
	}
	for _, item := range page.Items {
		if item.Outcome != OutcomeRenamed {
			t.Errorf("item outcome = %q, want renamed", item.Outcome)
		}
	}

	_, err = store.Query("bogus", 0, "")
	if !errors.Is(err, ErrInvalidOutcome) {
		t.Errorf("Query invalid outcome error = %v, want wrapping ErrInvalidOutcome", err)
	}
}

func TestHistoryPagination(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "history.jsonl")

	entries := make([]HistoryEntry, 7)
	for i := range entries {
		outcome := OutcomeImported
		if i%2 == 1 {
			outcome = OutcomeRenamed
		}
		entries[i] = HistoryEntry{Time: fixedHistoryTime(i), Path: fmt.Sprintf("p%d", i), Outcome: outcome, Bytes: int64(i)}
	}
	store := NewHistoryStore(path)
	if err := store.Append(entries...); err != nil {
		t.Fatalf("Append: %v", err)
	}

	wantPaths := []string{"p6", "p5", "p4", "p3", "p2", "p1", "p0"}

	tests := []struct {
		name    string
		outcome string
		limit   int
	}{
		{"all", "", 3},
		{"filtered", OutcomeRenamed, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var want []string
			for i := len(entries) - 1; i >= 0; i-- {
				if tc.outcome == "" || entries[i].Outcome == tc.outcome {
					want = append(want, entries[i].Path)
				}
			}
			if tc.name == "all" {
				want = wantPaths
			}

			var got []string
			cursor := ""
			pages := 0
			for {
				page, err := store.Query(tc.outcome, tc.limit, cursor)
				if err != nil {
					t.Fatalf("Query(cursor=%q): %v", cursor, err)
				}
				pages++
				if len(page.Items) > tc.limit {
					t.Fatalf("page size = %d, want <= %d", len(page.Items), tc.limit)
				}
				for _, item := range page.Items {
					got = append(got, item.Path)
				}
				cursor = page.NextCursor
				if cursor == "" {
					break
				}
				if pages > 10 {
					t.Fatal("pagination did not terminate")
				}
			}

			if len(got) != len(want) {
				t.Fatalf("got %d items (%v), want %d (%v)", len(got), got, len(want), want)
			}
			for i := range want {
				if got[i] != want[i] {
					t.Errorf("item[%d] = %q, want %q (got=%v want=%v)", i, got[i], want[i], got, want)
				}
			}
			// Last page must have had an empty cursor; ensured by loop exit.
		})
	}

	t.Run("invalid cursors", func(t *testing.T) {
		cursors := []string{"!!!not-base64", "bm90LWEtbnVtYmVy" /* base64("not-a-number") */}
		for _, cursor := range cursors {
			_, err := store.Query("", 3, cursor)
			if !errors.Is(err, ErrInvalidCursor) {
				t.Errorf("Query(cursor=%q) error = %v, want wrapping ErrInvalidCursor", cursor, err)
			}
		}
	})
}

func TestHistoryCompactionEntryCap(t *testing.T) {
	dir := t.TempDir()

	assertCompacted := func(t *testing.T, store *HistoryStore, path string, entries []HistoryEntry, cap int) {
		t.Helper()
		if err := store.Append(entries...); err != nil {
			t.Fatalf("Append: %v", err)
		}
		if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
			t.Fatalf("temp file %s.tmp still present (err=%v)", path, err)
		}

		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		lines := validHistoryLines(data)
		if len(lines) != cap {
			t.Fatalf("stored %d lines, want %d", len(lines), cap)
		}
		wantRemaining := entries[len(entries)-cap:]
		for i, line := range lines {
			var got HistoryEntry
			if err := json.Unmarshal(line, &got); err != nil {
				t.Fatalf("Unmarshal line %d: %v", i, err)
			}
			if got.Path != wantRemaining[i].Path {
				t.Errorf("file line[%d] path = %q, want %q", i, got.Path, wantRemaining[i].Path)
			}
		}

		reopened := NewHistoryStore(path)
		page, err := reopened.Query("", cap, "")
		if err != nil {
			t.Fatalf("Query: %v", err)
		}
		if len(page.Items) != cap {
			t.Fatalf("Query returned %d items, want %d", len(page.Items), cap)
		}
		for i := 0; i < cap; i++ {
			wantPath := entries[len(entries)-1-i].Path
			if page.Items[i].Path != wantPath {
				t.Errorf("reopened item[%d] path = %q, want %q", i, page.Items[i].Path, wantPath)
			}
		}
	}

	makeEntries := func(n int) []HistoryEntry {
		entries := make([]HistoryEntry, n)
		for i := range entries {
			entries[i] = HistoryEntry{Time: fixedHistoryTime(i), Path: fmt.Sprintf("e%d", i), Outcome: OutcomeImported, Bytes: int64(i)}
		}
		return entries
	}

	t.Run("incremental appends", func(t *testing.T) {
		path := filepath.Join(dir, "incremental.jsonl")
		store := NewHistoryStore(path)
		store.maxEntries = 5
		entries := makeEntries(8)
		for i := range entries {
			if err := store.Append(entries[i]); err != nil {
				t.Fatalf("Append %d: %v", i, err)
			}
		}
		if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
			t.Fatalf("temp file left behind: %v", err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		lines := validHistoryLines(data)
		if len(lines) != 5 {
			t.Fatalf("stored %d lines, want 5", len(lines))
		}
		reopened := NewHistoryStore(path)
		page, err := reopened.Query("", 5, "")
		if err != nil {
			t.Fatalf("Query: %v", err)
		}
		want := []string{"e7", "e6", "e5", "e4", "e3"}
		if len(page.Items) != len(want) {
			t.Fatalf("got %d items, want %d", len(page.Items), len(want))
		}
		for i, w := range want {
			if page.Items[i].Path != w {
				t.Errorf("item[%d] = %q, want %q", i, page.Items[i].Path, w)
			}
		}
	})

	t.Run("single append over cap", func(t *testing.T) {
		path := filepath.Join(dir, "single.jsonl")
		store := NewHistoryStore(path)
		store.maxEntries = 5
		assertCompacted(t, store, path, makeEntries(8), 5)
	})
}

func TestHistoryCompactionByteCap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bytes.jsonl")

	store := NewHistoryStore(path)
	store.maxEntries = 1000
	const maxBytes int64 = 400
	store.maxBytes = maxBytes

	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for i := 0; i < 22; i++ {
		e := HistoryEntry{
			Time:    base.Add(time.Duration(i) * time.Second),
			Path:    fmt.Sprintf("f%02d", i),
			Outcome: OutcomeImported,
			Bytes:   int64(i),
		}
		if err := store.Append(e); err != nil {
			t.Fatalf("Append %d: %v", i, err)
		}
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if info.Size() > maxBytes {
		t.Fatalf("file size = %d, want <= %d", info.Size(), maxBytes)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file left behind: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	lines := validHistoryLines(data)
	if len(lines) < 1 {
		t.Fatal("no valid lines remain")
	}
	// Every non-blank line must be valid JSONL.
	for i, raw := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		var e HistoryEntry
		if err := json.Unmarshal([]byte(raw), &e); err != nil {
			t.Fatalf("line %d is not valid JSON: %v (%q)", i, err, raw)
		}
	}

	var last HistoryEntry
	if err := json.Unmarshal(lines[len(lines)-1], &last); err != nil {
		t.Fatalf("Unmarshal last line: %v", err)
	}
	if last.Path != "f21" {
		t.Errorf("newest retained path = %q, want f21", last.Path)
	}

	var first HistoryEntry
	if err := json.Unmarshal(lines[0], &first); err != nil {
		t.Fatalf("Unmarshal first line: %v", err)
	}
	if first.Path == "f00" {
		t.Error("oldest entry f00 was not dropped")
	}

	page, err := store.Query("", 500, "")
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(page.Items) == 0 || page.Items[0].Path != "f21" {
		t.Errorf("Query newest item = %+v, want path f21", page.Items)
	}
}

func TestHistoryQueryLimitBounds(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "limits.jsonl")

	store := NewHistoryStore(path)
	store.maxEntries = 600

	entries := make([]HistoryEntry, 600)
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for i := range entries {
		entries[i] = HistoryEntry{
			Time:    base.Add(time.Duration(i) * time.Second),
			Path:    fmt.Sprintf("p%d", i),
			Outcome: OutcomeSkipped,
			Bytes:   1,
		}
	}
	if err := store.Append(entries...); err != nil {
		t.Fatalf("Append: %v", err)
	}

	tests := []struct {
		name  string
		limit int
		want  int
	}{
		{"zero uses default page size", 0, DefaultHistoryPageSize},
		{"negative uses default page size", -5, DefaultHistoryPageSize},
		{"within bounds", 1, 1},
		{"exactly max", MaxHistoryPageSize, 500},
		{"above max clamps to 500", 1000, 500},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			page, err := store.Query("", tc.limit, "")
			if err != nil {
				t.Fatalf("Query(limit=%d): %v", tc.limit, err)
			}
			if len(page.Items) != tc.want {
				t.Fatalf("len(Items) = %d, want %d", len(page.Items), tc.want)
			}
		})
	}
}

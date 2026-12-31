package syncer

import (
	"context"
	"testing"
	"time"

	"github.com/r1chjames/sftp-sync/internal/config"
)

func mustQuietHours(t *testing.T, start, end, tz string) *quietHours {
	t.Helper()
	q := newQuietHours(&config.QuietHoursConfig{Start: start, End: end, Timezone: tz})
	if q == nil {
		t.Fatalf("newQuietHours(%q, %q, %q) = nil", start, end, tz)
	}
	return q
}

func TestQuietHoursNilIsNeverQuiet(t *testing.T) {
	var q *quietHours
	now := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)
	if q.InQuietHours(now) {
		t.Fatal("nil quiet hours reported quiet")
	}
	if got := q.UntilQuietEnd(now); got != 0 {
		t.Fatalf("UntilQuietEnd = %v, want 0", got)
	}
}

func TestQuietHoursSameDayWindow(t *testing.T) {
	q := mustQuietHours(t, "09:00", "17:00", "UTC")
	tests := []struct {
		name string
		at   time.Time
		want bool
	}{
		{name: "before start", at: time.Date(2024, 6, 15, 8, 59, 59, 0, time.UTC), want: false},
		{name: "at start is included", at: time.Date(2024, 6, 15, 9, 0, 0, 0, time.UTC), want: true},
		{name: "inside", at: time.Date(2024, 6, 15, 12, 30, 0, 0, time.UTC), want: true},
		{name: "at end is excluded", at: time.Date(2024, 6, 15, 17, 0, 0, 0, time.UTC), want: false},
		{name: "after end", at: time.Date(2024, 6, 15, 20, 0, 0, 0, time.UTC), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := q.InQuietHours(tt.at); got != tt.want {
				t.Fatalf("InQuietHours(%v) = %v, want %v", tt.at, got, tt.want)
			}
		})
	}
}

func TestQuietHoursOvernightWraparound(t *testing.T) {
	q := mustQuietHours(t, "22:00", "07:00", "UTC")
	tests := []struct {
		name string
		at   time.Time
		want bool
	}{
		{name: "before start", at: time.Date(2024, 6, 15, 21, 59, 59, 0, time.UTC), want: false},
		{name: "at start is included", at: time.Date(2024, 6, 15, 22, 0, 0, 0, time.UTC), want: true},
		{name: "past midnight", at: time.Date(2024, 6, 16, 0, 30, 0, 0, time.UTC), want: true},
		{name: "before end", at: time.Date(2024, 6, 16, 6, 59, 59, 0, time.UTC), want: true},
		{name: "at end is excluded", at: time.Date(2024, 6, 16, 7, 0, 0, 0, time.UTC), want: false},
		{name: "daytime", at: time.Date(2024, 6, 16, 12, 0, 0, 0, time.UTC), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := q.InQuietHours(tt.at); got != tt.want {
				t.Fatalf("InQuietHours(%v) = %v, want %v", tt.at, got, tt.want)
			}
		})
	}
}

func TestQuietHoursUsesConfiguredTimezone(t *testing.T) {
	// 2024-06-15 18:00 UTC is 14:00 in New York (EDT) and 19:00 in London (BST).
	// A 09:00-17:00 window is therefore quiet in New York but not in UTC or
	// London.
	now := time.Date(2024, 6, 15, 18, 0, 0, 0, time.UTC)

	if q := mustQuietHours(t, "09:00", "17:00", "UTC"); q.InQuietHours(now) {
		t.Fatal("18:00 UTC should be outside 09:00-17:00 UTC")
	}
	if q := mustQuietHours(t, "09:00", "17:00", "America/New_York"); !q.InQuietHours(now) {
		t.Fatal("14:00 America/New_York should be inside 09:00-17:00 local window")
	}
	if q := mustQuietHours(t, "09:00", "17:00", "Europe/London"); q.InQuietHours(now) {
		t.Fatal("19:00 Europe/London should be outside 09:00-17:00 local window")
	}
	if q := mustQuietHours(t, "09:00", "17:00", ""); q.InQuietHours(now) {
		t.Fatal("empty timezone should default to UTC")
	}
}

func TestQuietHoursUntilQuietEnd(t *testing.T) {
	tests := []struct {
		name  string
		start string
		end   string
		at    time.Time
		want  time.Duration
	}{
		{
			name:  "outside window is zero",
			start: "09:00",
			end:   "17:00",
			at:    time.Date(2024, 6, 15, 8, 0, 0, 0, time.UTC),
			want:  0,
		},
		{
			name:  "same day window remaining",
			start: "09:00",
			end:   "17:00",
			at:    time.Date(2024, 6, 15, 15, 30, 0, 0, time.UTC),
			want:  90 * time.Minute,
		},
		{
			name:  "overnight before midnight ends tomorrow morning",
			start: "22:00",
			end:   "07:00",
			at:    time.Date(2024, 6, 15, 23, 15, 0, 0, time.UTC),
			want:  7*time.Hour + 45*time.Minute,
		},
		{
			name:  "overnight after midnight ends today morning",
			start: "22:00",
			end:   "07:00",
			at:    time.Date(2024, 6, 16, 5, 0, 0, 0, time.UTC),
			want:  2 * time.Hour,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := mustQuietHours(t, tt.start, tt.end, "UTC")
			if got := q.UntilQuietEnd(tt.at); got != tt.want {
				t.Fatalf("UntilQuietEnd(%v) = %v, want %v", tt.at, got, tt.want)
			}
		})
	}
}

func TestQuietHoursUntilQuietEndInTimezone(t *testing.T) {
	// 02:00 America/New_York on 2024-06-15 is 06:00 UTC. The 07:00 local end
	// is five hours later, even though the input time is expressed in UTC.
	q := mustQuietHours(t, "22:00", "07:00", "America/New_York")
	at := time.Date(2024, 6, 15, 6, 0, 0, 0, time.UTC)
	if got := q.UntilQuietEnd(at); got != 5*time.Hour {
		t.Fatalf("UntilQuietEnd = %v, want 5h", got)
	}
}

func TestQuietHoursGatesCycleStartAndResumes(t *testing.T) {
	s := testSyncer(t, time.Hour)
	// A short injected window makes the wake-up deterministic and fast while
	// exercising the real run loop. Fake local time is 12:00:00.
	base := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)
	window := time.Duration(250) * time.Millisecond
	s.schedule = &quietHours{
		start: 11 * time.Hour,
		end:   time.Duration(12)*time.Hour + window,
		loc:   time.UTC,
	}
	s.now = func() time.Time { return base }

	entered := make(chan struct{}, 4)
	var startedAt time.Time
	s.syncFn = func(context.Context) error {
		startedAt = time.Now()
		entered <- struct{}{}
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := time.Now()
	if err := s.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	deadline := time.Now().Add(time.Second)
	for !s.Status().PausedBySchedule && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	st := s.Status()
	if !st.PausedBySchedule {
		t.Fatal("PausedBySchedule = false while in quiet hours")
	}
	if st.Paused {
		t.Fatal("Paused = true; schedule must not look like a manual pause")
	}
	if st.Phase != PhasePaused {
		t.Fatalf("phase = %q, want %q during quiet hours", st.Phase, PhasePaused)
	}

	// SyncNow during quiet hours must not bypass the window.
	s.SyncNow()
	assertNoSignal(t, entered, 50*time.Millisecond, "cycle during quiet hours")

	waitForSignal(t, entered, "cycle after quiet hours end")
	if elapsed := startedAt.Sub(started); elapsed < window-20*time.Millisecond {
		t.Fatalf("cycle started after only %v, window was %v", elapsed, window)
	}
	if s.Status().PausedBySchedule {
		t.Fatal("PausedBySchedule = true after quiet hours ended")
	}

	s.Stop()
}

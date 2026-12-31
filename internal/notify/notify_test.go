package notify

import (
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/r1chjames/sftp-sync/internal/daemon"
)

func job(id, name string, st daemon.StatusResponse) daemon.JobResponse {
	return daemon.JobResponse{ID: id, Name: name, ConfigPath: "/home/me/" + id + ".yaml", LocalPath: "/tmp/" + id, Status: st}
}

func TestFirstSnapshotEmitsNothing(t *testing.T) {
	tr := NewTracker()
	failed := job("a", "Sony A7IV", daemon.StatusResponse{Phase: "error", LastError: "boom", Failed: 2})
	if events := tr.Update([]daemon.JobResponse{failed}); len(events) != 0 {
		t.Fatalf("first snapshot emitted %d events, want 0", len(events))
	}
	if events := tr.Update([]daemon.JobResponse{failed}); len(events) != 0 {
		t.Fatalf("repeated snapshot emitted %d events, want 0", len(events))
	}

	fresh := NewTracker()
	idle := job("a", "Sony A7IV", daemon.StatusResponse{Phase: "idle", Completed: 5})
	if events := fresh.Update([]daemon.JobResponse{idle}); len(events) != 0 {
		t.Fatalf("fresh idle snapshot emitted %d events, want 0", len(events))
	}
}

func TestZeroChangeActiveToIdleEmitsNothing(t *testing.T) {
	tr := NewTracker()
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "idle"})}); len(events) != 0 {
		t.Fatalf("idle baseline emitted %d events, want 0", len(events))
	}
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "downloading"})}); len(events) != 0 {
		t.Fatalf("downloading update emitted %d events, want 0", len(events))
	}
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "idle", Completed: 0, Skipped: 0, Failed: 0})}); len(events) != 0 {
		t.Fatalf("zero-change idle update emitted %d events, want 0", len(events))
	}
}

func TestMultiFileBatchEmitsOneSummary(t *testing.T) {
	tr := NewTracker()
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "idle"})}); len(events) != 0 {
		t.Fatalf("idle baseline emitted %d events, want 0", len(events))
	}
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "downloading", Completed: 18})}); len(events) != 0 {
		t.Fatalf("downloading update emitted %d events, want 0", len(events))
	}

	events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "idle", Completed: 18, Skipped: 2, Failed: 0})})
	if len(events) != 1 {
		t.Fatalf("idle completion emitted %d events, want 1", len(events))
	}
	ev := events[0]
	if ev.JobID != "a" {
		t.Fatalf("event JobID = %q, want %q", ev.JobID, "a")
	}
	if ev.JobName != "Sony A7IV" {
		t.Fatalf("event JobName = %q, want %q", ev.JobName, "Sony A7IV")
	}
	if ev.Completed != 18 {
		t.Fatalf("event Completed = %d, want 18", ev.Completed)
	}
	if ev.Skipped != 2 {
		t.Fatalf("event Skipped = %d, want 2", ev.Skipped)
	}
	if ev.Failed != 0 {
		t.Fatalf("event Failed = %d, want 0", ev.Failed)
	}
	if ev.IsError {
		t.Fatal("completion event marked as error")
	}
	if ev.Destination != "/tmp/a" {
		t.Fatalf("event Destination = %q, want %q", ev.Destination, "/tmp/a")
	}
	if !strings.Contains(ev.Title, "Sony A7IV — 18 imported, 2 skipped, 0 failed") {
		t.Fatalf("event Title = %q, want summary containing job name and counts", ev.Title)
	}
	if ev.Body != "Saved to /tmp/a" {
		t.Fatalf("event Body = %q, want %q", ev.Body, "Saved to /tmp/a")
	}
}

func TestActiveToErrorEmitsOneFailureAndDedupes(t *testing.T) {
	tr := NewTracker()
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "idle"})}); len(events) != 0 {
		t.Fatalf("idle baseline emitted %d events, want 0", len(events))
	}
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "downloading"})}); len(events) != 0 {
		t.Fatalf("downloading update emitted %d events, want 0", len(events))
	}

	failed := job("a", "Sony A7IV", daemon.StatusResponse{Phase: "error", Failed: 2, LastError: "connect: permission denied"})
	events := tr.Update([]daemon.JobResponse{failed})
	if len(events) != 1 {
		t.Fatalf("error update emitted %d events, want 1", len(events))
	}
	ev := events[0]
	if !ev.IsError {
		t.Fatal("failure event not marked as error")
	}
	if ev.Failed != 2 {
		t.Fatalf("event Failed = %d, want 2", ev.Failed)
	}
	if ev.JobName != "Sony A7IV" {
		t.Fatalf("event JobName = %q, want %q", ev.JobName, "Sony A7IV")
	}
	if !strings.Contains(ev.Title, "Sony A7IV") || !strings.Contains(ev.Title, "2 failed") {
		t.Fatalf("event Title = %q, want job name and failure count", ev.Title)
	}
	if !strings.Contains(ev.Body, "2 failed") || !strings.Contains(ev.Body, "connect: permission denied") {
		t.Fatalf("event Body = %q, want failure count and error", ev.Body)
	}
	if ev.Destination != "/tmp/a" {
		t.Fatalf("event Destination = %q, want %q", ev.Destination, "/tmp/a")
	}

	if events := tr.Update([]daemon.JobResponse{failed}); len(events) != 0 {
		t.Fatalf("identical error emitted %d events, want 0", len(events))
	}
	changed := job("a", "Sony A7IV", daemon.StatusResponse{Phase: "error", Failed: 2, LastError: "auth failed"})
	if events := tr.Update([]daemon.JobResponse{changed}); len(events) != 1 {
		t.Fatalf("changed error emitted %d events, want 1", len(events))
	}
}

func TestIdleToErrorWithNewErrorNotifiesOnce(t *testing.T) {
	tr := NewTracker()
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "idle"})}); len(events) != 0 {
		t.Fatalf("idle baseline emitted %d events, want 0", len(events))
	}

	boom := job("a", "Sony A7IV", daemon.StatusResponse{Phase: "error", LastError: "boom"})
	events := tr.Update([]daemon.JobResponse{boom})
	if len(events) != 1 {
		t.Fatalf("new error emitted %d events, want 1", len(events))
	}
	if !events[0].IsError {
		t.Fatal("new error event not marked as error")
	}
	if events := tr.Update([]daemon.JobResponse{boom}); len(events) != 0 {
		t.Fatalf("repeated error emitted %d events, want 0", len(events))
	}
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "idle", LastError: ""})}); len(events) != 0 {
		t.Fatalf("return to idle emitted %d events, want 0", len(events))
	}
	if events := tr.Update([]daemon.JobResponse{boom}); len(events) != 1 {
		t.Fatalf("repeated new error after idle emitted %d events, want 1", len(events))
	}
}

func TestDisabledTrackerEmitsNothing(t *testing.T) {
	tr := NewTracker()
	tr.Enabled = false
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "downloading"})}); len(events) != 0 {
		t.Fatalf("disabled downloading update emitted %d events, want 0", len(events))
	}
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "idle", Completed: 5, Skipped: 1})}); len(events) != 0 {
		t.Fatalf("disabled idle update emitted %d events, want 0", len(events))
	}
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "error", LastError: "boom"})}); len(events) != 0 {
		t.Fatalf("disabled error update emitted %d events, want 0", len(events))
	}

	tr.Enabled = true
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "idle", Completed: 5})}); len(events) != 0 {
		t.Fatalf("first enabled idle update emitted %d events, want 0", len(events))
	}
}

func TestQuietSuppressesCompletionsButNotErrors(t *testing.T) {
	tr := NewTracker()
	tr.Quiet = true
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "idle"})}); len(events) != 0 {
		t.Fatalf("idle baseline emitted %d events, want 0", len(events))
	}
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "downloading"})}); len(events) != 0 {
		t.Fatalf("downloading update emitted %d events, want 0", len(events))
	}
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "idle", Completed: 5, Skipped: 1})}); len(events) != 0 {
		t.Fatalf("quiet completion emitted %d events, want 0", len(events))
	}

	events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "error", LastError: "boom"})})
	if len(events) != 1 {
		t.Fatalf("quiet error emitted %d events, want 1", len(events))
	}
	if !events[0].IsError {
		t.Fatal("quiet error event not marked as error")
	}
}

func TestRemovedJobClearsTrackedState(t *testing.T) {
	tr := NewTracker()
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "idle"})}); len(events) != 0 {
		t.Fatalf("idle baseline emitted %d events, want 0", len(events))
	}
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "downloading"})}); len(events) != 0 {
		t.Fatalf("downloading update emitted %d events, want 0", len(events))
	}
	if events := tr.Update(nil); len(events) != 0 {
		t.Fatalf("removed jobs emitted %d events, want 0", len(events))
	}
	if len(tr.jobs) != 0 {
		t.Fatalf("tracked jobs after removal = %d, want 0", len(tr.jobs))
	}

	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "idle", Completed: 9})}); len(events) != 0 {
		t.Fatalf("new idle baseline emitted %d events, want 0", len(events))
	}
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "downloading"})}); len(events) != 0 {
		t.Fatalf("second downloading update emitted %d events, want 0", len(events))
	}
	events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "idle", Completed: 9})})
	if len(events) != 1 {
		t.Fatalf("completion after re-adding job emitted %d events, want 1", len(events))
	}
	if events[0].Completed != 9 {
		t.Fatalf("event Completed = %d, want 9", events[0].Completed)
	}
}

func TestFailureSummaryTruncatedTo200Chars(t *testing.T) {
	longErr := strings.Repeat("x", 500)
	tr := NewTracker()
	if events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "idle"})}); len(events) != 0 {
		t.Fatalf("idle baseline emitted %d events, want 0", len(events))
	}

	events := tr.Update([]daemon.JobResponse{job("a", "Sony A7IV", daemon.StatusResponse{Phase: "error", Failed: 3, LastError: longErr})})
	if len(events) != 1 {
		t.Fatalf("error update emitted %d events, want 1", len(events))
	}
	ev := events[0]
	if len([]rune(ev.Body)) > 200 {
		t.Fatalf("event body length = %d runes, want <= 200", len([]rune(ev.Body)))
	}
	if strings.Contains(ev.Body, longErr) {
		t.Fatal("event body contains full long error")
	}
	if !strings.Contains(ev.Body, "3 failed") {
		t.Fatalf("event body = %q, want failure count", ev.Body)
	}
	if !strings.HasSuffix(ev.Body, "…") {
		t.Fatalf("event body = %q, want ellipsis suffix", ev.Body)
	}
}

func TestCommandDarwinEscapesAppleScript(t *testing.T) {
	ev := Event{Title: `Sony "A7IV" \ test`, Body: "line1\nline2\r\npath \"x\" \\Y", IsError: true}
	name, args, ok := Command("darwin", ev)
	if !ok {
		t.Fatal("darwin command not supported")
	}
	if name != "osascript" {
		t.Fatalf("command name = %q, want osascript", name)
	}
	if len(args) != 2 {
		t.Fatalf("args length = %d, want 2", len(args))
	}
	if args[0] != "-e" {
		t.Fatalf("args[0] = %q, want -e", args[0])
	}
	script := args[1]
	want := `display notification "line1 line2 path \"x\" \\Y" with title "Sony \"A7IV\" \\ test"`
	if script != want {
		t.Fatalf("script = %q, want %q", script, want)
	}
	if strings.ContainsAny(script, "\r\n") {
		t.Fatalf("script contains a newline: %q", script)
	}
	switch name {
	case "sh", "bash", "zsh", "-c":
		t.Fatalf("command name = %q, want no shell", name)
	}
}

func TestCommandLinuxBuildsSafeArgv(t *testing.T) {
	ev := Event{Title: "Sony A7IV — 18 imported, 2 skipped, 0 failed", Body: "Saved to /tmp/my photos; rm -rf /", IsError: false}
	name, args, ok := Command("linux", ev)
	if !ok {
		t.Fatal("linux command not supported")
	}
	if name != "notify-send" {
		t.Fatalf("command name = %q, want notify-send", name)
	}
	if len(args) != 4 {
		t.Fatalf("args length = %d, want 4", len(args))
	}
	if args[0] != "--app-name=sftpsync" {
		t.Fatalf("args[0] = %q, want --app-name=sftpsync", args[0])
	}
	if args[1] != "--urgency=normal" {
		t.Fatalf("args[1] = %q, want --urgency=normal", args[1])
	}
	if args[2] != ev.Title {
		t.Fatalf("args[2] = %q, want %q", args[2], ev.Title)
	}
	if args[3] != ev.Body {
		t.Fatalf("args[3] = %q, want hostile body passed unmodified as %q", args[3], ev.Body)
	}

	ev.IsError = true
	_, errorArgs, ok := Command("linux", ev)
	if !ok {
		t.Fatal("linux command not supported for error event")
	}
	if len(errorArgs) != 4 {
		t.Fatalf("error args length = %d, want 4", len(errorArgs))
	}
	if errorArgs[1] != "--urgency=critical" {
		t.Fatalf("error args[1] = %q, want --urgency=critical", errorArgs[1])
	}
}

func TestCommandUnsupportedOS(t *testing.T) {
	_, _, ok := Command("plan9", Event{Title: "t", Body: "b"})
	if ok {
		t.Fatal("plan9 command unexpectedly supported")
	}
}

func TestNotifierSendCallsRunner(t *testing.T) {
	var gotName string
	var gotArgs []string
	n := Notifier{GOOS: "linux", Runner: func(name string, a ...string) error {
		gotName = name
		gotArgs = a
		return nil
	}}
	err := n.Send(Event{Title: "T", Body: "B", IsError: true})
	if err != nil {
		t.Fatalf("Send returned error: %v", err)
	}
	if gotName != "notify-send" {
		t.Fatalf("runner name = %q, want notify-send", gotName)
	}
	if len(gotArgs) < 2 {
		t.Fatalf("runner args = %v, want at least 2", gotArgs)
	}
	if gotArgs[1] != "--urgency=critical" {
		t.Fatalf("args[1] = %q, want --urgency=critical", gotArgs[1])
	}
}

func TestNotifierSendSkipsUnsupportedOS(t *testing.T) {
	n := Notifier{GOOS: "plan9", Runner: func(string, ...string) error {
		t.Fatal("runner called for unsupported OS")
		return nil
	}}
	if err := n.Send(Event{Title: "T", Body: "B"}); err != nil {
		t.Fatalf("Send returned error for unsupported OS: %v", err)
	}
}

func TestNotifierSendPropagatesRunnerError(t *testing.T) {
	want := errors.New("notify-send not found")
	n := Notifier{GOOS: "linux", Runner: func(string, ...string) error { return want }}
	err := n.Send(Event{Title: "T", Body: "B"})
	if !errors.Is(err, want) {
		t.Fatalf("Send error = %v, want %v", err, want)
	}
}

func TestNotifierSendDefaultsToRuntimeGOOS(t *testing.T) {
	ev := Event{Title: "T", Body: "B"}
	wantName, _, ok := Command(runtime.GOOS, ev)
	if !ok {
		t.Skip("unsupported test OS")
	}
	var gotName string
	n := Notifier{Runner: func(name string, a ...string) error {
		gotName = name
		return nil
	}}
	if err := n.Send(ev); err != nil {
		t.Fatalf("Send returned error: %v", err)
	}
	if gotName != wantName {
		t.Fatalf("runner name = %q, want %q", gotName, wantName)
	}
}

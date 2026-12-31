package notify

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/r1chjames/sftp-sync/internal/daemon"
)

type Event struct {
	JobID, JobName, Title, Body, Destination string
	IsError                                  bool
	Completed, Skipped, Failed               int
}

type jobState struct {
	phase, lastError string
}

type Tracker struct {
	Enabled bool
	Quiet   bool
	jobs    map[string]jobState
}

func NewTracker() *Tracker {
	return &Tracker{Enabled: true}
}

func (t *Tracker) Update(jobs []daemon.JobResponse) []Event {
	if !t.Enabled {
		t.jobs = nil
		return nil
	}
	if t.jobs == nil {
		t.jobs = make(map[string]jobState)
	}

	present := make(map[string]struct{}, len(jobs))
	var events []Event
	for _, j := range jobs {
		present[j.ID] = struct{}{}
		st := j.Status
		prev, seen := t.jobs[j.ID]
		if !seen {
			t.jobs[j.ID] = jobState{phase: st.Phase, lastError: st.LastError}
			continue
		}

		prevActive := prev.phase == "scanning" || prev.phase == "downloading"
		activeNow := st.Phase == "scanning" || st.Phase == "downloading"
		settled := prevActive && !activeNow && (st.Phase == "idle" || st.Phase == "error")
		newError := !activeNow && st.LastError != "" && st.LastError != prev.lastError

		if newError || (settled && st.Phase == "error" && (st.Failed > 0 || st.LastError != "")) {
			events = append(events, failureEvent(j, st))
		} else if settled && st.Phase == "idle" && st.Completed+st.Skipped+st.Failed > 0 {
			if st.Failed > 0 {
				events = append(events, failureEvent(j, st))
			} else if !t.Quiet {
				events = append(events, completionEvent(j, st))
			}
		}
		t.jobs[j.ID] = jobState{phase: st.Phase, lastError: st.LastError}
	}

	for id := range t.jobs {
		if _, ok := present[id]; !ok {
			delete(t.jobs, id)
		}
	}
	return events
}

func completionEvent(j daemon.JobResponse, st daemon.StatusResponse) Event {
	name := j.DisplayName()
	body := "Sync complete"
	if j.LocalPath != "" {
		body = "Saved to " + j.LocalPath
	}
	return Event{
		JobID:       j.ID,
		JobName:     name,
		Title:       fmt.Sprintf("%s — %d imported, %d skipped, %d failed", name, st.Completed, st.Skipped, st.Failed),
		Body:        body,
		Destination: j.LocalPath,
		Completed:   st.Completed,
		Skipped:     st.Skipped,
		Failed:      st.Failed,
	}
}

func failureEvent(j daemon.JobResponse, st daemon.StatusResponse) Event {
	name := j.DisplayName()
	title := name + " — sync error"
	if st.Failed > 0 {
		title = fmt.Sprintf("%s — %d failed", name, st.Failed)
	}

	parts := make([]string, 0, 2)
	if st.Failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", st.Failed))
	}
	if st.LastError != "" {
		parts = append(parts, st.LastError)
	}
	summary := strings.Join(parts, " · ")
	if summary == "" {
		summary = "sync error"
	}
	if utf8.RuneCountInString(summary) > 200 {
		runes := []rune(summary)
		summary = string(runes[:199]) + "…"
	}

	return Event{
		JobID:       j.ID,
		JobName:     name,
		Title:       title,
		Body:        summary,
		Destination: j.LocalPath,
		IsError:     true,
		Completed:   st.Completed,
		Skipped:     st.Skipped,
		Failed:      st.Failed,
	}
}

func Command(goos string, ev Event) (name string, args []string, ok bool) {
	switch goos {
	case "darwin":
		script := `display notification ` + appleScriptString(ev.Body) + ` with title ` + appleScriptString(ev.Title)
		return "osascript", []string{"-e", script}, true
	case "linux":
		urgency := "normal"
		if ev.IsError {
			urgency = "critical"
		}
		return "notify-send", []string{"--app-name=sftpsync", "--urgency=" + urgency, ev.Title, ev.Body}, true
	default:
		return "", nil, false
	}
}

func appleScriptString(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "\"", "\\\"")
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return `"` + s + `"`
}

type Notifier struct {
	Runner func(name string, args ...string) error
	GOOS   string
}

func (n Notifier) Send(ev Event) error {
	goos := n.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	name, args, ok := Command(goos, ev)
	if !ok {
		return nil
	}
	runner := n.Runner
	if runner == nil {
		runner = defaultRunner
	}
	return runner(name, args...)
}

func defaultRunner(name string, args ...string) error {
	return exec.Command(name, args...).Run()
}

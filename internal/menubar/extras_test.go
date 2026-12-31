package menubar

import (
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r1chjames/sftp-sync/internal/daemon"
)

func jobsN(n int) []daemon.JobResponse {
	jobs := make([]daemon.JobResponse, n)
	for i := range jobs {
		jobs[i] = daemon.JobResponse{ID: string(rune('a' + i%26))}
	}
	return jobs
}

func TestTotalPages(t *testing.T) {
	tests := []struct {
		total, pageSize, want int
	}{
		{0, 10, 1},
		{3, 10, 1},
		{10, 10, 1},
		{11, 10, 2},
		{25, 10, 3},
		{10, 0, 0},
	}
	for _, tt := range tests {
		if got := TotalPages(tt.total, tt.pageSize); got != tt.want {
			t.Fatalf("TotalPages(%d, %d) = %d, want %d", tt.total, tt.pageSize, got, tt.want)
		}
	}
}

func TestPageSlice(t *testing.T) {
	jobs := jobsN(25)

	if got := len(PageSlice(jobs, 0, 10)); got != 10 {
		t.Fatalf("page 0 len = %d, want 10", got)
	}
	if got := len(PageSlice(jobs, 1, 10)); got != 10 {
		t.Fatalf("page 1 len = %d, want 10", got)
	}
	if got := len(PageSlice(jobs, 2, 10)); got != 5 {
		t.Fatalf("last page len = %d, want 5", got)
	}
	if got := len(PageSlice(jobsN(11), 1, 10)); got != 1 {
		t.Fatalf("11 jobs page 1 len = %d, want 1", got)
	}
	// Out-of-range pages clamp to the last page, not off the end.
	if got := len(PageSlice(jobs, 99, 10)); got != 5 {
		t.Fatalf("clamped high page len = %d, want 5", got)
	}
	if got := len(PageSlice(jobs, -3, 10)); got != 10 {
		t.Fatalf("clamped negative page len = %d, want 10", got)
	}
	if got := PageSlice(nil, 0, 10); len(got) != 0 {
		t.Fatalf("empty jobs = %v, want no page", got)
	}
	if got := PageSlice(jobs, 0, 0); len(got) != 0 {
		t.Fatalf("zero page size = %v, want no page", got)
	}
}

func TestClampPageAndNav(t *testing.T) {
	if got := ClampPage(5, 2); got != 1 {
		t.Fatalf("ClampPage(5, 2) = %d, want 1", got)
	}
	if got := ClampPage(-1, 2); got != 0 {
		t.Fatalf("ClampPage(-1, 2) = %d, want 0", got)
	}

	prev, next := PageNav(0, 3)
	if prev || !next {
		t.Fatalf("first page nav = prev:%v next:%v, want false,true", prev, next)
	}
	prev, next = PageNav(1, 3)
	if !prev || !next {
		t.Fatalf("middle page nav = prev:%v next:%v, want true,true", prev, next)
	}
	prev, next = PageNav(2, 3)
	if !prev || next {
		t.Fatalf("last page nav = prev:%v next:%v, want true,false", prev, next)
	}
	prev, next = PageNav(0, 1)
	if prev || next {
		t.Fatalf("single page nav = prev:%v next:%v, want false,false", prev, next)
	}
}

func TestPageLabel(t *testing.T) {
	if got := PageLabel(0, 2, 12); got != "Page 1 of 2 (12 jobs)" {
		t.Fatalf("label = %q", got)
	}
	if got := PageLabel(1, 2, 12); got != "Page 2 of 2 (12 jobs)" {
		t.Fatalf("label = %q", got)
	}
	if got := PageLabel(9, 2, 12); got != "Page 2 of 2 (12 jobs)" {
		t.Fatalf("clamped label = %q", got)
	}
}

func TestPrefsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "menubar-prefs.json")

	// Missing file defaults to checking for updates.
	if prefs := LoadPrefs(path); !prefs.CheckForUpdates {
		t.Fatal("missing prefs should default CheckForUpdates to true")
	}

	want := Prefs{
		CheckForUpdates: false,
		LastUpdateCheck: time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC),
		LatestTag:       "v9.9.9",
	}
	if err := SavePrefs(path, want); err != nil {
		t.Fatalf("SavePrefs: %v", err)
	}
	got := LoadPrefs(path)
	if got.CheckForUpdates != want.CheckForUpdates {
		t.Fatalf("CheckForUpdates = %v, want %v", got.CheckForUpdates, want.CheckForUpdates)
	}
	if !got.LastUpdateCheck.Equal(want.LastUpdateCheck) {
		t.Fatalf("LastUpdateCheck = %v, want %v", got.LastUpdateCheck, want.LastUpdateCheck)
	}
	if got.LatestTag != want.LatestTag {
		t.Fatalf("LatestTag = %q, want %q", got.LatestTag, want.LatestTag)
	}
}

func TestUpdateCheckDue(t *testing.T) {
	now := time.Date(2025, 1, 2, 12, 0, 0, 0, time.UTC)
	if !UpdateCheckDue(time.Time{}, now, 24*time.Hour) {
		t.Fatal("never checked should be due")
	}
	if UpdateCheckDue(now.Add(-time.Hour), now, 24*time.Hour) {
		t.Fatal("checked an hour ago should not be due")
	}
	if !UpdateCheckDue(now.Add(-25*time.Hour), now, 24*time.Hour) {
		t.Fatal("checked over a day ago should be due")
	}
	if UpdateCheckDue(now.Add(time.Hour), now, 24*time.Hour) {
		t.Fatal("a future timestamp should not trigger another check")
	}
}

func TestUpdateNotice(t *testing.T) {
	notice, pageURL := UpdateNotice("0.4.0", "v0.5.0")
	if notice != "Update available: v0.5.0" {
		t.Fatalf("notice = %q", notice)
	}
	if pageURL != ReleasePageBase+"v0.5.0" {
		t.Fatalf("url = %q", pageURL)
	}

	// Missing v prefix is normalised for the row and URL.
	notice, pageURL = UpdateNotice("0.4.0", "0.5.0")
	if notice != "Update available: v0.5.0" || pageURL != ReleasePageBase+"v0.5.0" {
		t.Fatalf("notice, url = %q, %q", notice, pageURL)
	}

	// Same or older releases stay silent.
	if notice, pageURL := UpdateNotice("0.5.0", "v0.5.0"); notice != "" || pageURL != "" {
		t.Fatalf("same version notice = %q, %q, want empty", notice, pageURL)
	}
	if notice, pageURL := UpdateNotice("0.6.0", "v0.5.0"); notice != "" || pageURL != "" {
		t.Fatalf("older version notice = %q, %q, want empty", notice, pageURL)
	}
	// Dev builds surface a real release.
	if notice, _ := UpdateNotice("dev", "v0.1.0"); notice != "Update available: v0.1.0" {
		t.Fatalf("dev notice = %q", notice)
	}
}

func TestCheckForUpdateSilentOnFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	defer srv.Close()

	client := &http.Client{Timeout: 2 * time.Second}
	if notice, pageURL := CheckForUpdate(client, "0.4.0", srv.URL); notice != "" || pageURL != "" {
		t.Fatalf("failed check = %q, %q, want silent", notice, pageURL)
	}
}

func TestCheckForUpdate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"tag_name":"v1.2.3"}`)
	}))
	defer srv.Close()

	client := &http.Client{Timeout: 2 * time.Second}
	notice, pageURL := CheckForUpdate(client, "1.2.2", srv.URL)
	if notice != "Update available: v1.2.3" {
		t.Fatalf("notice = %q", notice)
	}
	if pageURL != ReleasePageBase+"v1.2.3" {
		t.Fatalf("url = %q", pageURL)
	}
}

func TestLaunchAgentPlistPathIsDistinctFromDaemon(t *testing.T) {
	path := LaunchAgentPlistPath("/Users/me")
	want := "/Users/me/Library/LaunchAgents/com.r1chjames.sftpsyncbar.plist"
	if path != want {
		t.Fatalf("path = %q, want %q", path, want)
	}
	if strings.Contains(path, "sftpsyncd") {
		t.Fatalf("path = %q, must not be the daemon's LaunchAgent", path)
	}
}

func TestLaunchAgentPlistIsValidAndEscaped(t *testing.T) {
	executable := `/Applications/sftpsyncbar.app/Contents/MacOS/sftpsyncbar <& "test">`
	plist := LaunchAgentPlist(executable)

	if !strings.Contains(plist, "com.r1chjames.sftpsyncbar") {
		t.Fatalf("plist missing label:\n%s", plist)
	}
	if strings.Contains(plist, "<&") || strings.Contains(plist, `"test"`) {
		t.Fatalf("plist contains unescaped path:\n%s", plist)
	}
	if !strings.Contains(plist, "RunAtLoad") {
		t.Fatalf("plist missing RunAtLoad:\n%s", plist)
	}

	// Parse every token so malformed XML fails the test.
	dec := xml.NewDecoder(strings.NewReader(plist))
	var text strings.Builder
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("plist is not well-formed XML: %v\n%s", err, plist)
		}
		if cd, ok := tok.(xml.CharData); ok {
			text.Write(cd)
		}
	}
	if !strings.Contains(text.String(), executable) {
		t.Fatalf("decoded plist does not contain the original executable path:\n%s", plist)
	}
}

func TestLaunchAtLoginEnabled(t *testing.T) {
	dir := t.TempDir()
	plist := filepath.Join(dir, "com.r1chjames.sftpsyncbar.plist")

	if LaunchAtLoginEnabled(plist) {
		t.Fatal("missing plist should report disabled")
	}
	if err := os.WriteFile(plist, []byte("plist"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !LaunchAtLoginEnabled(plist) {
		t.Fatal("present plist should report enabled")
	}
}

func TestJobWizardURL(t *testing.T) {
	if got := JobWizardURL("http://127.0.0.1:1234/"); got != "http://127.0.0.1:1234/#/jobs/new" {
		t.Fatalf("URL = %q", got)
	}
	if got := JobWizardURL("http://127.0.0.1:1234"); got != "http://127.0.0.1:1234/#/jobs/new" {
		t.Fatalf("URL = %q", got)
	}
	if got := JobWizardURL("http://127.0.0.1:4321/#token=secret"); got != "http://127.0.0.1:4321/#token=secret" {
		t.Fatalf("token URL = %q, want the fragment preserved unchanged", got)
	}
	if got := JobWizardURL("  "); got != "" {
		t.Fatalf("blank URL = %q, want empty", got)
	}
}

func TestVersionLabel(t *testing.T) {
	if got := VersionLabel("dev"); got != "" {
		t.Fatalf("dev label = %q, want empty", got)
	}
	if got := VersionLabel(""); got != "" {
		t.Fatalf("empty label = %q, want empty", got)
	}
	if got := VersionLabel("0.5.0"); got != "sftpsyncbar 0.5.0" {
		t.Fatalf("label = %q", got)
	}
}

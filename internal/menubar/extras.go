package menubar

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/r1chjames/sftp-sync/internal/daemon"
	"github.com/r1chjames/sftp-sync/internal/selfmanage"
)

// Pagination helpers keep the menu compact while making every job reachable.

// TotalPages is how many pages a list of total jobs needs, at least one.
func TotalPages(total, pageSize int) int {
	if pageSize <= 0 {
		return 0
	}
	if total <= 0 {
		return 1
	}
	return (total + pageSize - 1) / pageSize
}

// ClampPage folds a page index into 0..totalPages-1.
func ClampPage(page, totalPages int) int {
	if totalPages <= 1 || page < 0 {
		return 0
	}
	if page >= totalPages {
		return totalPages - 1
	}
	return page
}

// PageSlice returns the jobs on a page, with the page index clamped so an
// out-of-range page (after jobs are removed) lands on the last page.
func PageSlice(jobs []daemon.JobResponse, page, pageSize int) []daemon.JobResponse {
	if pageSize <= 0 || len(jobs) == 0 {
		return nil
	}
	page = ClampPage(page, TotalPages(len(jobs), pageSize))
	start := page * pageSize
	if start >= len(jobs) {
		return nil
	}
	end := start + pageSize
	if end > len(jobs) {
		end = len(jobs)
	}
	return jobs[start:end]
}

// PageLabel renders the menu row that says which page is shown.
func PageLabel(page, totalPages, totalJobs int) string {
	if totalPages < 1 {
		totalPages = 1
	}
	page = ClampPage(page, totalPages)
	return fmt.Sprintf("Page %d of %d (%d %s)", page+1, totalPages, totalJobs, plural(totalJobs, "job", "jobs"))
}

// PageNav reports whether previous and next are worth offering from a page.
func PageNav(page, totalPages int) (prev, next bool) {
	page = ClampPage(page, totalPages)
	return page > 0, page < totalPages-1
}

// Prefs are the menu-bar app's persisted preferences.
type Prefs struct {
	CheckForUpdates bool      `json:"check_for_updates"`
	LastUpdateCheck time.Time `json:"last_update_check,omitempty"`
	LatestTag       string    `json:"latest_tag,omitempty"`
}

// DefaultPrefs turns the subtle update check on.
func DefaultPrefs() Prefs {
	return Prefs{CheckForUpdates: true}
}

// PrefsPath is where the menu-bar preferences live.
func PrefsPath(homeDir string) string {
	return filepath.Join(homeDir, ".local", "share", "sftpsync", "menubar-prefs.json")
}

// LoadPrefs reads preferences, falling back to defaults when the file is
// missing or unreadable so the app always starts.
func LoadPrefs(path string) Prefs {
	if path == "" {
		return DefaultPrefs()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return DefaultPrefs()
	}
	p := DefaultPrefs()
	if err := json.Unmarshal(data, &p); err != nil {
		return DefaultPrefs()
	}
	return p
}

// SavePrefs writes preferences atomically.
func SavePrefs(path string, p Prefs) error {
	if path == "" {
		return errors.New("prefs path is empty")
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".menubar-prefs-*.json")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(name)
		}
	}()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// Update check constants.
const (
	// LatestReleaseEndpoint is the GitHub API endpoint for the latest release.
	LatestReleaseEndpoint = "https://api.github.com/repos/r1chjames/sftp-sync/releases/latest"
	ReleasePageBase       = "https://github.com/r1chjames/sftp-sync/releases/tag/"
	UpdateCheckInterval   = 24 * time.Hour
)

// UpdateCheckDue reports whether a background update check is due. A missing
// last check means due, so a fresh install checks once at startup.
func UpdateCheckDue(last, now time.Time, every time.Duration) bool {
	if every <= 0 || last.IsZero() {
		return true
	}
	if now.Before(last) {
		return false
	}
	return now.Sub(last) >= every
}

type releaseInfo struct {
	TagName string `json:"tag_name"`
}

// FetchLatestReleaseTag queries GitHub for the latest release tag.
func FetchLatestReleaseTag(client *http.Client, endpoint string) (string, error) {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	if endpoint == "" {
		endpoint = LatestReleaseEndpoint
	}
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "sftpsyncbar")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("latest release: HTTP %d", resp.StatusCode)
	}
	var info releaseInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&info); err != nil {
		return "", err
	}
	tag := strings.TrimSpace(info.TagName)
	if tag == "" {
		return "", errors.New("latest release is missing tag_name")
	}
	return tag, nil
}

// UpdateNotice formats the subtle update row and the release page URL for a
// newer release, or ("", "") when the current version is up to date.
func UpdateNotice(current, latest string) (notice, pageURL string) {
	latest = strings.TrimSpace(latest)
	if !selfmanage.UpdateAvailable(current, latest) {
		return "", ""
	}
	if !strings.HasPrefix(latest, "v") && !strings.HasPrefix(latest, "V") {
		latest = "v" + latest
	}
	return fmt.Sprintf("Update available: %s", latest), ReleasePageBase + url.PathEscape(latest)
}

// CheckForUpdate queries GitHub and returns the update row, staying silent on
// any network or API failure.
func CheckForUpdate(client *http.Client, current, endpoint string) (notice, pageURL string) {
	tag, err := FetchLatestReleaseTag(client, endpoint)
	if err != nil {
		return "", ""
	}
	return UpdateNotice(current, tag)
}

// Launch at login.
const LaunchAgentLabel = "com.r1chjames.sftpsyncbar"

// LaunchAgentPlistPath is the per-user LaunchAgent path for the menu-bar app.
// It is deliberately separate from the daemon's LaunchAgent so toggling the
// app's login item never affects sftpsyncd.
func LaunchAgentPlistPath(homeDir string) string {
	return filepath.Join(homeDir, "Library", "LaunchAgents", LaunchAgentLabel+".plist")
}

// LaunchAgentPlist renders the LaunchAgent property list for the app bundle
// executable. The path is XML-escaped.
func LaunchAgentPlist(executable string) string {
	var escaped strings.Builder
	_ = xml.EscapeText(&escaped, []byte(executable))
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>` + LaunchAgentLabel + `</string>
    <key>ProgramArguments</key>
    <array>
        <string>` + escaped.String() + `</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
</dict>
</plist>
`
}

// LaunchAtLoginEnabled reports whether the app's LaunchAgent is installed.
func LaunchAtLoginEnabled(plistPath string) bool {
	_, err := os.Stat(plistPath)
	return err == nil
}

// JobWizardURL builds the dashboard URL that opens the new-job wizard directly.
// A base URL that already carries a fragment (such as the #token= bootstrap
// token printed by `sftpsync ui`) is returned unchanged so the token is not
// corrupted; deep-linking is handled by the dashboard instead.
func JobWizardURL(base string) string {
	b := strings.TrimSpace(base)
	if b == "" {
		return ""
	}
	if strings.Contains(b, "#") {
		return b
	}
	return strings.TrimRight(b, "/") + "/#/jobs/new"
}

// VersionLabel is the disabled footer row text, empty for dev builds.
func VersionLabel(version string) string {
	v := strings.TrimSpace(version)
	if v == "" || v == "dev" {
		return ""
	}
	return "sftpsyncbar " + v
}

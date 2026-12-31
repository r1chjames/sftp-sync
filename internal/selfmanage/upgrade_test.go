package selfmanage

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUpdateAvailable(t *testing.T) {
	tests := []struct {
		name    string
		current string
		target  string
		want    bool
	}{
		{"patch upgrade with leading v", "v0.1.11", "0.1.12", true},
		{"equal with mixed leading v", "0.1.12", "v0.1.12", false},
		{"dev is always eligible", "dev", "v0.1.12", true},
		{"dev target is never an update", "v0.1.11", "dev", false},
		{"major upgrade", "v1.9.0", "v2.0.0", true},
		{"downgrade is not an update", "v2.0.0", "v1.9.0", false},
		{"numeric comparison", "v0.9.0", "v0.10.0", true},
		{"invalid current with valid target", "unknown", "v0.1.0", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := UpdateAvailable(tt.current, tt.target); got != tt.want {
				t.Fatalf("UpdateAvailable(%q, %q) = %v, want %v", tt.current, tt.target, got, tt.want)
			}
		})
	}
}

func TestCompareVersions(t *testing.T) {
	if got, ok := CompareVersions("v0.1.11", "0.1.12"); !ok || got != -1 {
		t.Fatalf("CompareVersions = (%d, %v), want (-1, true)", got, ok)
	}
	if got, ok := CompareVersions("v1.2.3", "1.2.3"); !ok || got != 0 {
		t.Fatalf("CompareVersions = (%d, %v), want (0, true)", got, ok)
	}
	if _, ok := CompareVersions("dev", "v0.1.0"); ok {
		t.Fatal("CompareVersions should report dev as non-semver")
	}
}

type testResponse struct {
	status int
	body   []byte
}

func newReleaseServer(t *testing.T, responses map[string]testResponse, requests *[]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests != nil {
			*requests = append(*requests, r.URL.Path)
		}
		resp, ok := responses[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		status := resp.status
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = w.Write(resp.body)
	}))
}

func testEnv(t *testing.T) (Env, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	home := t.TempDir()
	binDir := filepath.Join(home, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	env := Env{
		Version:    "v0.1.11",
		OS:         "linux",
		Arch:       "amd64",
		HomeDir:    home,
		BinDir:     binDir,
		Runner:     func(string, ...string) error { return nil },
		Stdout:     &out,
		Stderr:     &errOut,
		Stdin:      strings.NewReader(""),
		HTTPClient: &http.Client{Timeout: 5 * time.Second},
	}
	return env, &out, &errOut
}

func writeExecutable(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func makeTarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		hdr := &tar.Header{Name: name, Mode: 0o755, Size: int64(len(content))}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
		hdr.SetMode(0o755)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestUpgradeCheckReportsVersionsWithoutChanges(t *testing.T) {
	env, out, _ := testEnv(t)
	syncPath := filepath.Join(env.BinDir, "sftpsync")
	daemonPath := filepath.Join(env.BinDir, "sftpsyncd")
	writeExecutable(t, syncPath, "old-sync")
	writeExecutable(t, daemonPath, "old-daemon")

	var requests []string
	srv := newReleaseServer(t, map[string]testResponse{
		"/repos/r1chjames/sftp-sync/releases/latest": {body: []byte(`{"tag_name":"v0.1.12"}`)},
	}, &requests)
	defer srv.Close()
	env.APIBaseURL = srv.URL
	env.DownloadBaseURL = srv.URL

	if err := Upgrade(env, UpgradeOptions{Check: true}); err != nil {
		t.Fatalf("Upgrade(check) error: %v", err)
	}
	for _, want := range []string{
		"current version: v0.1.11",
		"target version:  v0.1.12",
		"update available: yes",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output missing %q:\n%s", want, out.String())
		}
	}
	if len(requests) != 1 || requests[0] != "/repos/r1chjames/sftp-sync/releases/latest" {
		t.Fatalf("requests = %v, want only the latest-release lookup", requests)
	}
	if got := readFileString(t, syncPath); got != "old-sync" {
		t.Fatalf("sftpsync changed to %q during --check", got)
	}
	if got := readFileString(t, daemonPath); got != "old-daemon" {
		t.Fatalf("sftpsyncd changed to %q during --check", got)
	}
}

func TestUpgradeCheckWithVersionUsesTagEndpoint(t *testing.T) {
	env, out, _ := testEnv(t)
	var requests []string
	srv := newReleaseServer(t, map[string]testResponse{
		"/repos/r1chjames/sftp-sync/releases/tags/v0.1.12": {body: []byte(`{"tag_name":"v0.1.12"}`)},
	}, &requests)
	defer srv.Close()
	env.APIBaseURL = srv.URL
	env.DownloadBaseURL = srv.URL

	if err := Upgrade(env, UpgradeOptions{Version: "v0.1.12", Check: true}); err != nil {
		t.Fatalf("Upgrade(check --version) error: %v", err)
	}
	if len(requests) != 1 || requests[0] != "/repos/r1chjames/sftp-sync/releases/tags/v0.1.12" {
		t.Fatalf("requests = %v, want the tag lookup", requests)
	}
	if !strings.Contains(out.String(), "update available: yes") {
		t.Fatalf("output missing update verdict:\n%s", out.String())
	}
}

func TestUpgradeChecksumMismatchFailsClosed(t *testing.T) {
	archive := makeTarGz(t, map[string]string{
		"sftpsync":  "new-sync",
		"sftpsyncd": "new-daemon",
	})
	const asset = "sftp-sync_0.1.12_linux_amd64.tar.gz"
	const checksums = "sftp-sync_0.1.12_checksums.txt"

	tests := []struct {
		name     string
		checksum string
	}{
		{
			name:     "mismatch",
			checksum: "0000000000000000000000000000000000000000000000000000000000000000  " + asset + "\n",
		},
		{
			name:     "missing entry",
			checksum: sha256Hex(archive) + "  other.tar.gz\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, out, _ := testEnv(t)
			syncPath := filepath.Join(env.BinDir, "sftpsync")
			daemonPath := filepath.Join(env.BinDir, "sftpsyncd")
			writeExecutable(t, syncPath, "old-sync")
			writeExecutable(t, daemonPath, "old-daemon")

			srv := newReleaseServer(t, map[string]testResponse{
				"/repos/r1chjames/sftp-sync/releases/latest":                  {body: []byte(`{"tag_name":"v0.1.12"}`)},
				"/r1chjames/sftp-sync/releases/download/v0.1.12/" + asset:     {body: archive},
				"/r1chjames/sftp-sync/releases/download/v0.1.12/" + checksums: {body: []byte(tt.checksum)},
			}, nil)
			defer srv.Close()
			env.APIBaseURL = srv.URL
			env.DownloadBaseURL = srv.URL

			err := Upgrade(env, UpgradeOptions{})
			if err == nil {
				t.Fatal("Upgrade succeeded with a bad checksum")
			}
			if !strings.Contains(err.Error(), "checksum") {
				t.Fatalf("error = %v, want checksum failure", err)
			}
			if got := readFileString(t, syncPath); got != "old-sync" {
				t.Fatalf("sftpsync replaced despite checksum failure: %q", got)
			}
			if got := readFileString(t, daemonPath); got != "old-daemon" {
				t.Fatalf("sftpsyncd replaced despite checksum failure: %q", got)
			}
			if strings.Contains(out.String(), "installed") {
				t.Fatalf("output claimed installation after failure:\n%s", out.String())
			}
		})
	}
}

func TestUpgradeValidArchiveReplacesBinariesAtomically(t *testing.T) {
	archive := makeTarGz(t, map[string]string{
		"sftpsync":  "new-sync",
		"sftpsyncd": "new-daemon",
	})
	const asset = "sftp-sync_0.1.12_linux_amd64.tar.gz"
	const checksums = "sftp-sync_0.1.12_checksums.txt"

	env, out, _ := testEnv(t)
	writeExecutable(t, filepath.Join(env.BinDir, "sftpsync"), "old-sync")
	writeExecutable(t, filepath.Join(env.BinDir, "sftpsyncd"), "old-daemon")

	srv := newReleaseServer(t, map[string]testResponse{
		"/repos/r1chjames/sftp-sync/releases/latest":                  {body: []byte(`{"tag_name":"v0.1.12"}`)},
		"/r1chjames/sftp-sync/releases/download/v0.1.12/" + asset:     {body: archive},
		"/r1chjames/sftp-sync/releases/download/v0.1.12/" + checksums: {body: []byte(sha256Hex(archive) + "  " + asset + "\n")},
	}, nil)
	defer srv.Close()
	env.APIBaseURL = srv.URL
	env.DownloadBaseURL = srv.URL

	if err := Upgrade(env, UpgradeOptions{}); err != nil {
		t.Fatalf("Upgrade error: %v", err)
	}
	for name, want := range map[string]string{"sftpsync": "new-sync", "sftpsyncd": "new-daemon"} {
		p := filepath.Join(env.BinDir, name)
		if got := readFileString(t, p); got != want {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o755 {
			t.Fatalf("%s mode = %o, want 0755", name, info.Mode().Perm())
		}
	}
	entries, err := os.ReadDir(env.BinDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			t.Fatalf("left temporary file %s behind", entry.Name())
		}
	}
	if !strings.Contains(out.String(), "systemctl --user restart sftpsyncd") {
		t.Fatalf("output missing restart hint:\n%s", out.String())
	}
}

func TestUpgradeArchiveWithoutDaemonLeavesSiblingUnchanged(t *testing.T) {
	archive := makeTarGz(t, map[string]string{"sftpsync": "new-sync"})
	const asset = "sftp-sync_0.1.12_linux_amd64.tar.gz"
	const checksums = "sftp-sync_0.1.12_checksums.txt"

	env, out, _ := testEnv(t)
	syncPath := filepath.Join(env.BinDir, "sftpsync")
	daemonPath := filepath.Join(env.BinDir, "sftpsyncd")
	writeExecutable(t, syncPath, "old-sync")
	writeExecutable(t, daemonPath, "old-daemon")

	srv := newReleaseServer(t, map[string]testResponse{
		"/repos/r1chjames/sftp-sync/releases/latest":                  {body: []byte(`{"tag_name":"v0.1.12"}`)},
		"/r1chjames/sftp-sync/releases/download/v0.1.12/" + asset:     {body: archive},
		"/r1chjames/sftp-sync/releases/download/v0.1.12/" + checksums: {body: []byte(sha256Hex(archive) + "  " + asset + "\n")},
	}, nil)
	defer srv.Close()
	env.APIBaseURL = srv.URL
	env.DownloadBaseURL = srv.URL

	if err := Upgrade(env, UpgradeOptions{}); err != nil {
		t.Fatalf("Upgrade error: %v", err)
	}
	if got := readFileString(t, syncPath); got != "new-sync" {
		t.Fatalf("sftpsync = %q, want new-sync", got)
	}
	if got := readFileString(t, daemonPath); got != "old-daemon" {
		t.Fatalf("sftpsyncd = %q, want old-daemon to be preserved", got)
	}
	if !strings.Contains(out.String(), "sftpsyncd not found in archive") {
		t.Fatalf("output missing missing-daemon note:\n%s", out.String())
	}
}

func TestUpgradeAlreadyUpToDateDoesNotDownload(t *testing.T) {
	env, out, _ := testEnv(t)
	syncPath := filepath.Join(env.BinDir, "sftpsync")
	writeExecutable(t, syncPath, "old-sync")

	var requests []string
	srv := newReleaseServer(t, map[string]testResponse{
		"/repos/r1chjames/sftp-sync/releases/latest": {body: []byte(`{"tag_name":"v0.1.11"}`)},
	}, &requests)
	defer srv.Close()
	env.APIBaseURL = srv.URL
	env.DownloadBaseURL = srv.URL

	if err := Upgrade(env, UpgradeOptions{}); err != nil {
		t.Fatalf("Upgrade error: %v", err)
	}
	if len(requests) != 1 {
		t.Fatalf("requests = %v, want only the release lookup", requests)
	}
	if !strings.Contains(out.String(), "already up to date") {
		t.Fatalf("output missing up-to-date message:\n%s", out.String())
	}
	if got := readFileString(t, syncPath); got != "old-sync" {
		t.Fatalf("sftpsync changed to %q", got)
	}
}

func TestUpgradeExplicitVersionForcesReinstall(t *testing.T) {
	archive := makeTarGz(t, map[string]string{
		"sftpsync":  "new-sync",
		"sftpsyncd": "new-daemon",
	})
	const asset = "sftp-sync_0.1.11_linux_amd64.tar.gz"
	const checksums = "sftp-sync_0.1.11_checksums.txt"

	env, _, _ := testEnv(t)
	writeExecutable(t, filepath.Join(env.BinDir, "sftpsync"), "old-sync")
	writeExecutable(t, filepath.Join(env.BinDir, "sftpsyncd"), "old-daemon")

	srv := newReleaseServer(t, map[string]testResponse{
		"/repos/r1chjames/sftp-sync/releases/tags/v0.1.11":            {body: []byte(`{"tag_name":"v0.1.11"}`)},
		"/r1chjames/sftp-sync/releases/download/v0.1.11/" + asset:     {body: archive},
		"/r1chjames/sftp-sync/releases/download/v0.1.11/" + checksums: {body: []byte(sha256Hex(archive) + "  " + asset + "\n")},
	}, nil)
	defer srv.Close()
	env.APIBaseURL = srv.URL
	env.DownloadBaseURL = srv.URL

	if err := Upgrade(env, UpgradeOptions{Version: "v0.1.11"}); err != nil {
		t.Fatalf("Upgrade error: %v", err)
	}
	if got := readFileString(t, filepath.Join(env.BinDir, "sftpsync")); got != "new-sync" {
		t.Fatalf("sftpsync = %q, want reinstall", got)
	}
}

func TestUpgradeDarwinReplacesAppBundle(t *testing.T) {
	env, out, _ := testEnv(t)
	env.OS = "darwin"
	env.Arch = "arm64"
	appPath := filepath.Join(env.HomeDir, "Applications", "sftpsyncbar.app")
	writeExecutable(t, filepath.Join(appPath, "Contents", "MacOS", "sftpsyncbar"), "old-app")
	writeExecutable(t, filepath.Join(appPath, "Contents", "old-only.txt"), "old")
	env.AppPath = appPath
	writeExecutable(t, filepath.Join(env.BinDir, "sftpsync"), "old-sync")
	writeExecutable(t, filepath.Join(env.BinDir, "sftpsyncd"), "old-daemon")

	archive := makeTarGz(t, map[string]string{
		"sftpsync":  "new-sync",
		"sftpsyncd": "new-daemon",
	})
	appZip := makeZip(t, map[string]string{
		"sftpsyncbar.app/Contents/MacOS/sftpsyncbar": "new-app",
	})
	const asset = "sftp-sync_0.1.12_darwin_arm64.tar.gz"
	const checksums = "sftp-sync_0.1.12_checksums.txt"
	const appAsset = "sftpsyncbar-darwin-arm64.zip"
	base := "/r1chjames/sftp-sync/releases/download/v0.1.12/"

	srv := newReleaseServer(t, map[string]testResponse{
		"/repos/r1chjames/sftp-sync/releases/latest": {body: []byte(`{"tag_name":"v0.1.12"}`)},
		base + asset:                {body: archive},
		base + checksums:            {body: []byte(sha256Hex(archive) + "  " + asset + "\n")},
		base + appAsset:             {body: appZip},
		base + appAsset + ".sha256": {body: []byte(sha256Hex(appZip) + "  " + appAsset + "\n")},
	}, nil)
	defer srv.Close()
	env.APIBaseURL = srv.URL
	env.DownloadBaseURL = srv.URL

	if err := Upgrade(env, UpgradeOptions{}); err != nil {
		t.Fatalf("Upgrade error: %v", err)
	}
	if got := readFileString(t, filepath.Join(appPath, "Contents", "MacOS", "sftpsyncbar")); got != "new-app" {
		t.Fatalf("app binary = %q, want new-app", got)
	}
	if _, err := os.Stat(filepath.Join(appPath, "Contents", "old-only.txt")); !os.IsNotExist(err) {
		t.Fatalf("old app file should have been removed, err=%v", err)
	}
	if got := readFileString(t, filepath.Join(env.BinDir, "sftpsync")); got != "new-sync" {
		t.Fatalf("sftpsync = %q, want new-sync", got)
	}
	if !strings.Contains(out.String(), "launchctl kickstart") {
		t.Fatalf("output missing launchctl restart hint:\n%s", out.String())
	}
}

func TestUpgradeDarwinAppChecksumMismatchLeavesBinariesUntouched(t *testing.T) {
	env, _, _ := testEnv(t)
	env.OS = "darwin"
	env.Arch = "arm64"
	appPath := filepath.Join(env.HomeDir, "Applications", "sftpsyncbar.app")
	writeExecutable(t, filepath.Join(appPath, "Contents", "MacOS", "sftpsyncbar"), "old-app")
	env.AppPath = appPath
	writeExecutable(t, filepath.Join(env.BinDir, "sftpsync"), "old-sync")
	writeExecutable(t, filepath.Join(env.BinDir, "sftpsyncd"), "old-daemon")

	archive := makeTarGz(t, map[string]string{
		"sftpsync":  "new-sync",
		"sftpsyncd": "new-daemon",
	})
	appZip := makeZip(t, map[string]string{
		"sftpsyncbar.app/Contents/MacOS/sftpsyncbar": "new-app",
	})
	const asset = "sftp-sync_0.1.12_darwin_arm64.tar.gz"
	const checksums = "sftp-sync_0.1.12_checksums.txt"
	const appAsset = "sftpsyncbar-darwin-arm64.zip"
	base := "/r1chjames/sftp-sync/releases/download/v0.1.12/"

	srv := newReleaseServer(t, map[string]testResponse{
		"/repos/r1chjames/sftp-sync/releases/latest": {body: []byte(`{"tag_name":"v0.1.12"}`)},
		base + asset:                {body: archive},
		base + checksums:            {body: []byte(sha256Hex(archive) + "  " + asset + "\n")},
		base + appAsset:             {body: appZip},
		base + appAsset + ".sha256": {body: []byte("0000000000000000000000000000000000000000000000000000000000000000  " + appAsset + "\n")},
	}, nil)
	defer srv.Close()
	env.APIBaseURL = srv.URL
	env.DownloadBaseURL = srv.URL

	err := Upgrade(env, UpgradeOptions{})
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("error = %v, want app checksum failure", err)
	}
	if got := readFileString(t, filepath.Join(env.BinDir, "sftpsync")); got != "old-sync" {
		t.Fatalf("sftpsync replaced before app verification: %q", got)
	}
	if got := readFileString(t, filepath.Join(appPath, "Contents", "MacOS", "sftpsyncbar")); got != "old-app" {
		t.Fatalf("app replaced despite checksum failure: %q", got)
	}
}

func TestUpgradeDarwinSkipsUnavailableApp(t *testing.T) {
	env, out, _ := testEnv(t)
	env.OS = "darwin"
	env.Arch = "amd64"
	appPath := filepath.Join(env.HomeDir, "Applications", "sftpsyncbar.app")
	writeExecutable(t, filepath.Join(appPath, "Contents", "MacOS", "sftpsyncbar"), "old-app")
	env.AppPath = appPath
	writeExecutable(t, filepath.Join(env.BinDir, "sftpsync"), "old-sync")

	archive := makeTarGz(t, map[string]string{
		"sftpsync":  "new-sync",
		"sftpsyncd": "new-daemon",
	})
	const asset = "sftp-sync_0.1.12_darwin_amd64.tar.gz"
	const checksums = "sftp-sync_0.1.12_checksums.txt"
	base := "/r1chjames/sftp-sync/releases/download/v0.1.12/"

	srv := newReleaseServer(t, map[string]testResponse{
		"/repos/r1chjames/sftp-sync/releases/latest": {body: []byte(`{"tag_name":"v0.1.12"}`)},
		base + asset:     {body: archive},
		base + checksums: {body: []byte(sha256Hex(archive) + "  " + asset + "\n")},
	}, nil)
	defer srv.Close()
	env.APIBaseURL = srv.URL
	env.DownloadBaseURL = srv.URL

	if err := Upgrade(env, UpgradeOptions{}); err != nil {
		t.Fatalf("Upgrade error: %v", err)
	}
	if got := readFileString(t, filepath.Join(env.BinDir, "sftpsync")); got != "new-sync" {
		t.Fatalf("sftpsync = %q, want new-sync", got)
	}
	if got := readFileString(t, filepath.Join(appPath, "Contents", "MacOS", "sftpsyncbar")); got != "old-app" {
		t.Fatalf("app = %q, want old-app to be preserved", got)
	}
	if !strings.Contains(out.String(), "not available") {
		t.Fatalf("output missing unavailable-app note:\n%s", out.String())
	}
}

// Package selfmanage implements the CLI lifecycle commands: upgrading the
// installed binaries from GitHub releases and uninstalling the service.
package selfmanage

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	repoSlug            = "r1chjames/sftp-sync"
	launchAgentLabel    = "com.r1chjames.sftpsyncd"
	defaultAPIBaseURL   = "https://api.github.com"
	defaultDownloadBase = "https://github.com"
	defaultAppPath      = "/Applications/sftpsyncbar.app"
)

// Runner executes an external command; output is discarded.
type Runner func(name string, args ...string) error

// Env is the machine-facing surface of the lifecycle commands. Zero fields use
// defaults, and tests inject temp paths, a fake runner and an httptest URL.
type Env struct {
	Version string

	OS   string
	Arch string

	HomeDir    string
	BinDir     string
	Executable string
	AppPath    string

	APIBaseURL      string
	DownloadBaseURL string
	HTTPClient      *http.Client

	Runner   Runner
	Shutdown func() error

	Stdout io.Writer
	Stderr io.Writer
	Stdin  io.Reader
}

// DefaultEnv returns an Env wired to the current machine.
func DefaultEnv() Env {
	home, _ := os.UserHomeDir()
	exe, _ := os.Executable()
	return Env{
		OS:         runtime.GOOS,
		Arch:       runtime.GOARCH,
		HomeDir:    home,
		Executable: exe,
		HTTPClient: &http.Client{Timeout: 5 * time.Minute},
		Runner:     execRunner,
		Stdout:     os.Stdout,
		Stderr:     os.Stderr,
		Stdin:      os.Stdin,
	}
}

func execRunner(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Run()
}

func runCommand(env Env, name string, args ...string) error {
	if env.Runner == nil {
		return execRunner(name, args...)
	}
	return env.Runner(name, args...)
}

func stdoutOf(env Env) io.Writer {
	if env.Stdout != nil {
		return env.Stdout
	}
	return os.Stdout
}

func stderrOf(env Env) io.Writer {
	if env.Stderr != nil {
		return env.Stderr
	}
	return os.Stderr
}

func stdinOf(env Env) io.Reader {
	if env.Stdin != nil {
		return env.Stdin
	}
	return os.Stdin
}

func httpClientOf(env Env) *http.Client {
	if env.HTTPClient != nil {
		return env.HTTPClient
	}
	return &http.Client{Timeout: 5 * time.Minute}
}

func osNameOf(env Env) string {
	if env.OS != "" {
		return env.OS
	}
	return runtime.GOOS
}

func archOf(env Env) string {
	if env.Arch != "" {
		return env.Arch
	}
	return runtime.GOARCH
}

func homeDirOf(env Env) (string, error) {
	if env.HomeDir != "" {
		return env.HomeDir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("determine home directory: %w", err)
	}
	if home == "" {
		return "", errors.New("cannot determine home directory")
	}
	return home, nil
}

func binDirOf(env Env) (string, error) {
	if env.BinDir != "" {
		return filepath.Clean(env.BinDir), nil
	}
	exe := env.Executable
	if exe == "" {
		pathToExe, err := os.Executable()
		if err != nil {
			return "", fmt.Errorf("locate executable: %w", err)
		}
		exe = pathToExe
	}
	abs, err := filepath.Abs(exe)
	if err != nil {
		return "", fmt.Errorf("resolve executable path: %w", err)
	}
	return filepath.Dir(abs), nil
}

func appPathOf(env Env, osName string) string {
	if osName != "darwin" {
		return ""
	}
	if env.AppPath != "" {
		return env.AppPath
	}
	return defaultAppPath
}

type semver struct {
	major, minor, patch int
}

func normalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	return v
}

func parseSemver(v string) (semver, bool) {
	parts := strings.Split(normalizeVersion(v), ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	var nums [3]int
	for i, p := range parts {
		if p == "" {
			return semver{}, false
		}
		for _, r := range p {
			if r < '0' || r > '9' {
				return semver{}, false
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return semver{}, false
		}
		nums[i] = n
	}
	return semver{nums[0], nums[1], nums[2]}, true
}

func compareSemver(a, b semver) int {
	if a.major != b.major {
		return sign(a.major - b.major)
	}
	if a.minor != b.minor {
		return sign(a.minor - b.minor)
	}
	return sign(a.patch - b.patch)
}

func sign(n int) int {
	switch {
	case n < 0:
		return -1
	case n > 0:
		return 1
	}
	return 0
}

// CompareVersions compares two version strings numerically when both are
// MAJOR.MINOR.PATCH (with an optional leading v). It reports ok=false when
// either side is not that form.
func CompareVersions(a, b string) (int, bool) {
	av, aok := parseSemver(a)
	bv, bok := parseSemver(b)
	if !aok || !bok {
		return 0, false
	}
	return compareSemver(av, bv), true
}

// UpdateAvailable reports whether target should be installed over current.
// A dev build is always eligible for a real release.
func UpdateAvailable(current, target string) bool {
	c := normalizeVersion(current)
	t := normalizeVersion(target)
	if t == "" || t == "dev" {
		return false
	}
	if c == "" || c == "dev" {
		return true
	}
	if c == t {
		return false
	}
	cv, cok := parseSemver(c)
	tv, tok := parseSemver(t)
	switch {
	case cok && tok:
		return compareSemver(tv, cv) > 0
	case !cok && tok:
		return true
	default:
		return false
	}
}

type releaseInfo struct {
	TagName string `json:"tag_name"`
}

func apiBase(env Env) string {
	base := strings.TrimRight(env.APIBaseURL, "/")
	if base == "" {
		return defaultAPIBaseURL
	}
	return base
}

func downloadBase(env Env) string {
	base := strings.TrimRight(env.DownloadBaseURL, "/")
	if base != "" {
		return base
	}
	api := strings.TrimRight(env.APIBaseURL, "/")
	if api != "" && api != defaultAPIBaseURL {
		return api
	}
	return defaultDownloadBase
}

func assetURL(env Env, tag, asset string) string {
	return fmt.Sprintf("%s/%s/releases/download/%s/%s",
		downloadBase(env), repoSlug, url.PathEscape(tag), url.PathEscape(asset))
}

func fetchReleaseTag(env Env, client *http.Client, requested string) (string, error) {
	req := strings.TrimSpace(requested)
	endpoint := apiBase(env) + "/repos/" + repoSlug + "/releases/latest"
	if req != "" {
		endpoint = apiBase(env) + "/repos/" + repoSlug + "/releases/tags/" + url.PathEscape(req)
	}
	info, status, err := getRelease(client, endpoint)
	if err != nil {
		return "", err
	}
	if status == http.StatusNotFound && req != "" && !strings.HasPrefix(req, "v") && !strings.HasPrefix(req, "V") {
		endpoint = apiBase(env) + "/repos/" + repoSlug + "/releases/tags/" + url.PathEscape("v"+normalizeVersion(req))
		info, status, err = getRelease(client, endpoint)
		if err != nil {
			return "", err
		}
	}
	if status != http.StatusOK {
		if req == "" {
			return "", fmt.Errorf("fetch latest release: HTTP %d", status)
		}
		return "", fmt.Errorf("fetch release %q: HTTP %d", req, status)
	}
	tag := strings.TrimSpace(info.TagName)
	if tag == "" {
		if req == "" {
			return "", errors.New("release response is missing tag_name")
		}
		tag = req
		if !strings.HasPrefix(tag, "v") && !strings.HasPrefix(tag, "V") {
			tag = "v" + tag
		}
	}
	return tag, nil
}

func getRelease(client *http.Client, endpoint string) (releaseInfo, int, error) {
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return releaseInfo{}, 0, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "sftpsync-upgrade")
	resp, err := client.Do(req)
	if err != nil {
		return releaseInfo{}, 0, fmt.Errorf("fetch release: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return releaseInfo{}, resp.StatusCode, nil
	}
	var info releaseInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&info); err != nil {
		return releaseInfo{}, resp.StatusCode, fmt.Errorf("decode release: %w", err)
	}
	return info, resp.StatusCode, nil
}

func downloadRequired(client *http.Client, rawURL, dest string) error {
	resp, err := client.Get(rawURL)
	if err != nil {
		return fmt.Errorf("download %s: %w", rawURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: HTTP %d", rawURL, resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, resp.Body); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func downloadOptional(client *http.Client, rawURL, dest string) (bool, error) {
	resp, err := client.Get(rawURL)
	if err != nil {
		return false, fmt.Errorf("download %s: %w", rawURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("download %s: HTTP %d", rawURL, resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return false, err
	}
	out, err := os.Create(dest)
	if err != nil {
		return false, err
	}
	if _, err := io.Copy(out, resp.Body); err != nil {
		out.Close()
		return false, err
	}
	if err := out.Close(); err != nil {
		return false, err
	}
	return true, nil
}

func getOptionalBytes(client *http.Client, rawURL string) ([]byte, bool, error) {
	resp, err := client.Get(rawURL)
	if err != nil {
		return nil, false, fmt.Errorf("download %s: %w", rawURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("download %s: HTTP %d", rawURL, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

func expectedChecksum(checksumText, asset string) (string, bool) {
	var fallback string
	for _, line := range strings.Split(checksumText, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) == 0 {
			continue
		}
		if len(fields) >= 2 {
			name := strings.TrimPrefix(fields[1], "*")
			name = strings.ReplaceAll(name, "\\", "/")
			if name == asset || path.Base(name) == asset {
				return strings.ToLower(fields[0]), true
			}
			continue
		}
		if fallback == "" {
			fallback = strings.ToLower(fields[0])
		}
	}
	if fallback != "" {
		return fallback, true
	}
	return "", false
}

func verifyFileSHA256(filePath, checksumText, asset string) error {
	expected, ok := expectedChecksum(checksumText, asset)
	if !ok {
		return fmt.Errorf("no checksum entry for %s", asset)
	}
	f, err := os.Open(filePath)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(actual, expected) {
		return fmt.Errorf("checksum mismatch for %s: expected %s, got %s", asset, expected, actual)
	}
	return nil
}

func extractBinaries(archivePath, destDir string) (hasSync, hasDaemon bool, err error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return false, false, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return false, false, fmt.Errorf("open gzip: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return false, false, fmt.Errorf("read archive: %w", err)
		}
		if !hdr.FileInfo().Mode().IsRegular() {
			continue
		}
		base := path.Base(filepath.ToSlash(hdr.Name))
		if base != "sftpsync" && base != "sftpsyncd" {
			continue
		}
		target := filepath.Join(destDir, base)
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return false, false, err
		}
		if _, err := io.Copy(out, tr); err != nil {
			out.Close()
			return false, false, err
		}
		if err := out.Close(); err != nil {
			return false, false, err
		}
		if err := os.Chmod(target, 0o755); err != nil {
			return false, false, err
		}
		if base == "sftpsync" {
			hasSync = true
		} else {
			hasDaemon = true
		}
	}
	return hasSync, hasDaemon, nil
}

func replaceFromFile(dst, src string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeAtomic(dst, in, 0o755)
}

func writeAtomic(dst string, r io.Reader, mode os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(dst)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := io.Copy(tmp, r); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func replaceAppFromZip(zipPath, appPath string) error {
	parent := filepath.Dir(appPath)
	workDir, err := os.MkdirTemp(parent, ".sftpsyncbar-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(workDir)
	extractDir := filepath.Join(workDir, "new")
	if err := os.MkdirAll(extractDir, 0o755); err != nil {
		return err
	}
	if err := extractZip(zipPath, extractDir); err != nil {
		return err
	}
	newApp := filepath.Join(extractDir, filepath.Base(appPath))
	if info, statErr := os.Stat(newApp); statErr != nil || !info.IsDir() {
		entries, _ := os.ReadDir(extractDir)
		found := false
		for _, entry := range entries {
			if entry.IsDir() && strings.HasSuffix(entry.Name(), ".app") {
				newApp = filepath.Join(extractDir, entry.Name())
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("zip does not contain %s", filepath.Base(appPath))
		}
	}
	oldDir, err := os.MkdirTemp(parent, ".sftpsyncbar-old-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(oldDir)
	backup := filepath.Join(oldDir, filepath.Base(appPath))
	if err := os.Rename(appPath, backup); err != nil {
		return err
	}
	if err := os.Rename(newApp, appPath); err != nil {
		if restoreErr := os.Rename(backup, appPath); restoreErr != nil {
			return fmt.Errorf("swap app: %v (restore failed: %v)", err, restoreErr)
		}
		return err
	}
	return nil
}

func extractZip(zipPath, destDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("open zip: %w", err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		clean := filepath.Clean(f.Name)
		if clean == "." || clean == ".." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe path in zip: %s", f.Name)
		}
		target := filepath.Join(destDir, clean)
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		mode := f.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		if strings.Contains(filepath.ToSlash(f.Name), "Contents/MacOS/") {
			mode |= 0o111
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			rc.Close()
			return err
		}
		if _, err := io.Copy(out, rc); err != nil {
			out.Close()
			rc.Close()
			return err
		}
		rc.Close()
		if err := out.Close(); err != nil {
			return err
		}
		if err := os.Chmod(target, mode); err != nil {
			return err
		}
	}
	return nil
}

func printRestartHint(w io.Writer, osName string) {
	switch osName {
	case "darwin":
		fmt.Fprintf(w, "restart the daemon: launchctl kickstart -k gui/%d/%s (or run `sftpsync stop` and start sftpsyncd again)\n", os.Getuid(), launchAgentLabel)
	case "linux":
		fmt.Fprintln(w, "restart the daemon: systemctl --user restart sftpsyncd (or run `sftpsync stop` and start sftpsyncd again)")
	default:
		fmt.Fprintln(w, "restart the daemon: run `sftpsync stop` and start sftpsyncd again")
	}
}

// UpgradeOptions controls Upgrade.
type UpgradeOptions struct {
	Version string
	Check   bool
}

// Upgrade fetches a release, verifies its SHA-256 checksums and atomically
// replaces sftpsync and its sibling sftpsyncd (and sftpsyncbar.app on macOS).
func Upgrade(env Env, opts UpgradeOptions) error {
	stdout := stdoutOf(env)
	client := httpClientOf(env)
	requested := strings.TrimSpace(opts.Version)

	tag, err := fetchReleaseTag(env, client, requested)
	if err != nil {
		return err
	}
	target := strings.TrimSpace(tag)
	available := UpdateAvailable(env.Version, target)

	if opts.Check {
		fmt.Fprintf(stdout, "current version: %s\n", env.Version)
		fmt.Fprintf(stdout, "target version:  %s\n", target)
		if available {
			fmt.Fprintln(stdout, "update available: yes")
		} else {
			fmt.Fprintln(stdout, "update available: no")
		}
		return nil
	}

	if requested == "" && !available {
		fmt.Fprintf(stdout, "already up to date: %s\n", env.Version)
		return nil
	}

	osName := osNameOf(env)
	arch := archOf(env)
	version := normalizeVersion(target)
	archiveName := fmt.Sprintf("sftp-sync_%s_%s_%s.tar.gz", version, osName, arch)
	checksumsName := fmt.Sprintf("sftp-sync_%s_checksums.txt", version)

	fmt.Fprintf(stdout, "upgrading %s -> %s (%s/%s)\n", env.Version, target, osName, arch)

	tmpDir, err := os.MkdirTemp("", "sftpsync-upgrade-*")
	if err != nil {
		return fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	archivePath := filepath.Join(tmpDir, archiveName)
	if err := downloadRequired(client, assetURL(env, tag, archiveName), archivePath); err != nil {
		return err
	}
	checksumsPath := filepath.Join(tmpDir, checksumsName)
	if err := downloadRequired(client, assetURL(env, tag, checksumsName), checksumsPath); err != nil {
		return err
	}
	checksumBytes, err := os.ReadFile(checksumsPath)
	if err != nil {
		return err
	}
	if err := verifyFileSHA256(archivePath, string(checksumBytes), archiveName); err != nil {
		return fmt.Errorf("verify %s: %w", archiveName, err)
	}
	fmt.Fprintf(stdout, "verified sha256 checksum for %s\n", archiveName)

	extractDir := filepath.Join(tmpDir, "extract")
	if err := os.MkdirAll(extractDir, 0o755); err != nil {
		return err
	}
	hasSync, hasDaemon, err := extractBinaries(archivePath, extractDir)
	if err != nil {
		return err
	}
	if !hasSync {
		return fmt.Errorf("archive %s does not contain sftpsync", archiveName)
	}

	// Prepare and verify the macOS app bundle before replacing any binaries.
	appPath := appPathOf(env, osName)
	var guiZipPath, appNote string
	if appPath != "" {
		if _, err := os.Stat(appPath); err == nil {
			guiAsset := fmt.Sprintf("sftpsyncbar-darwin-%s.zip", arch)
			sumBytes, found, err := getOptionalBytes(client, assetURL(env, tag, guiAsset+".sha256"))
			if err != nil {
				return err
			}
			if !found {
				appNote = fmt.Sprintf("sftpsyncbar.app is not available for darwin/%s; skipping app update", arch)
			} else {
				candidate := filepath.Join(tmpDir, guiAsset)
				downloaded, err := downloadOptional(client, assetURL(env, tag, guiAsset), candidate)
				if err != nil {
					return err
				}
				if !downloaded {
					appNote = fmt.Sprintf("sftpsyncbar.app is not available for darwin/%s; skipping app update", arch)
				} else {
					if err := verifyFileSHA256(candidate, string(sumBytes), guiAsset); err != nil {
						return fmt.Errorf("verify %s: %w", guiAsset, err)
					}
					guiZipPath = candidate
					fmt.Fprintf(stdout, "verified sha256 checksum for %s\n", guiAsset)
				}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("inspect %s: %w", appPath, err)
		}
	}

	binDir, err := binDirOf(env)
	if err != nil {
		return err
	}
	syncDst := filepath.Join(binDir, "sftpsync")
	if err := replaceFromFile(syncDst, filepath.Join(extractDir, "sftpsync")); err != nil {
		return fmt.Errorf("install sftpsync: %w", err)
	}
	fmt.Fprintf(stdout, "installed %s\n", syncDst)

	daemonDst := filepath.Join(binDir, "sftpsyncd")
	if hasDaemon {
		if err := replaceFromFile(daemonDst, filepath.Join(extractDir, "sftpsyncd")); err != nil {
			return fmt.Errorf("install sftpsyncd: %w", err)
		}
		fmt.Fprintf(stdout, "installed %s\n", daemonDst)
	} else {
		fmt.Fprintf(stdout, "sftpsyncd not found in archive; left %s unchanged\n", daemonDst)
	}

	if guiZipPath != "" {
		if err := replaceAppFromZip(guiZipPath, appPath); err != nil {
			return fmt.Errorf("install %s: %w", filepath.Base(appPath), err)
		}
		fmt.Fprintf(stdout, "updated %s\n", appPath)
	} else if appNote != "" {
		fmt.Fprintln(stdout, appNote)
	}

	fmt.Fprintf(stdout, "upgraded to %s\n", target)
	printRestartHint(stdout, osName)
	return nil
}

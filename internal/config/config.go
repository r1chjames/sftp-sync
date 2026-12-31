package config

import (
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"github.com/r1chjames/sftp-sync/internal/secrets"
	"gopkg.in/yaml.v3"
)

type SFTPConfig struct {
	Host                  string `yaml:"host"`
	Port                  int    `yaml:"port"`
	User                  string `yaml:"user"`
	Password              string `yaml:"password"`
	PasswordFile          string `yaml:"password_file"`
	PasswordKeychain      string `yaml:"password_keychain"`
	PassphraseFile        string `yaml:"passphrase_file"`
	PassphraseKeychain    string `yaml:"passphrase_keychain"`
	KeyPath               string `yaml:"key_path"`
	RemotePath            string `yaml:"remote_path"`
	InsecureIgnoreHostKey bool   `yaml:"insecure_ignore_host_key"`
}

// Collision policies, applied when the destination for a downloaded file is
// already occupied by something else.
const (
	// CollisionError fails the file.
	CollisionError = "error"
	// CollisionSkip leaves the existing file alone and records a skip.
	CollisionSkip = "skip"
	// CollisionRename writes IMG_0001-2.JPG beside an existing IMG_0001.JPG.
	CollisionRename = "rename"
)

// Verification modes, deciding how far the daemon goes to be sure that a local
// file and the remote file it represents are the same file.
const (
	// VerifySize trusts the manifest's modification time and size.
	VerifySize = "size"
	// VerifySHA256 compares content hashes, at the cost of reading the remote
	// file again.
	VerifySHA256 = "sha256"
)

// QuietHoursConfig is a daily window during which no new scan or download
// may start. Start and End are 24-hour "HH:MM" in Timezone (IANA name,
// defaulting to UTC). A window whose Start is after its End wraps past
// midnight, and Start must differ from End.
type QuietHoursConfig struct {
	Start    string `yaml:"start"`    // "HH:MM" 24-hour
	End      string `yaml:"end"`      // "HH:MM" 24-hour
	Timezone string `yaml:"timezone"` // IANA name, e.g. "Europe/London"; defaults to UTC when empty
}

// Parse validates the quiet-hours window and returns its boundaries as
// durations since local midnight, together with the configured location.
func (q *QuietHoursConfig) Parse() (start, end time.Duration, loc *time.Location, err error) {
	if q == nil {
		return 0, 0, nil, fmt.Errorf("quiet_hours is nil")
	}
	start, err = parseClock(q.Start)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("sync.quiet_hours.start: %w", err)
	}
	end, err = parseClock(q.End)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("sync.quiet_hours.end: %w", err)
	}
	if start == end {
		return 0, 0, nil, fmt.Errorf("sync.quiet_hours: start and end must differ")
	}
	tz := q.Timezone
	if tz == "" {
		tz = "UTC"
	}
	loc, err = time.LoadLocation(tz)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("sync.quiet_hours.timezone: %w", err)
	}
	return start, end, loc, nil
}

func parseClock(value string) (time.Duration, error) {
	if len(value) != 5 {
		return 0, fmt.Errorf("%q must be HH:MM", value)
	}
	t, err := time.Parse("15:04", value)
	if err != nil {
		return 0, fmt.Errorf("%q must be HH:MM between 00:00 and 23:59", value)
	}
	return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute, nil
}

type SyncConfig struct {
	Interval        time.Duration     `yaml:"interval"`
	Workers         int               `yaml:"workers"`
	Extensions      []string          `yaml:"extensions"`
	Include         []string          `yaml:"include"`
	Exclude         []string          `yaml:"exclude"`
	FolderStructure string            `yaml:"folder_structure"`  // "none", "year", "year_month", or "year_month_day"
	CollisionPolicy string            `yaml:"collision_policy"`  // "error", "skip", or "rename"
	MaxAttempts     int               `yaml:"max_attempts"`      // per-file transfer attempts, including the first
	Verify          string            `yaml:"verify"`            // "size" or "sha256"
	GroupSidecars   *bool             `yaml:"group_sidecars"`    // nil defaults to true
	MaxBytesPerSec  int64             `yaml:"max_bytes_per_sec"` // 0 means unlimited; negative is rejected
	Since           string            `yaml:"since"`
	Until           string            `yaml:"until"`
	QuietHours      *QuietHoursConfig `yaml:"quiet_hours"`
}

func (c SyncConfig) ShouldGroupSidecars() bool {
	return c.GroupSidecars == nil || *c.GroupSidecars
}

// parseDateBound parses a date-only or RFC3339 bound. A date-only end bound
// includes the entire day through its final nanosecond.
func parseDateBound(value string, endOfDay bool) (time.Time, bool, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false, nil
	}
	if date, err := time.Parse("2006-01-02", value); err == nil {
		if endOfDay {
			date = date.Add(24*time.Hour - time.Nanosecond)
		}
		return date, true, nil
	}
	instant, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("%q must be YYYY-MM-DD or RFC3339", value)
	}
	return instant, true, nil
}

type Config struct {
	// Name is an optional human-readable label for the job. An empty name is
	// valid; clients fall back to the config filename stem or job ID.
	Name      string     `yaml:"name"`
	SFTP      SFTPConfig `yaml:"sftp"`
	LocalPath string     `yaml:"local_path"`
	Sync      SyncConfig `yaml:"sync"`
	StatePath string     `yaml:"state_path"`

	configPath      string
	passwordFromEnv bool
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config: %w", err)
	}

	cfg := &Config{
		SFTP: SFTPConfig{Port: 22},
		Sync: SyncConfig{
			Interval: 60 * time.Second,
			Workers:  4,
		},
	}

	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}

	raw := cfg.SFTP.Password
	cfg.passwordFromEnv = raw != "" && strings.Contains(raw, "${")

	cfg.SFTP.Password, err = secrets.ExpandEnvStrict(cfg.SFTP.Password)
	if err != nil {
		return nil, fmt.Errorf("sftp.password: %w", err)
	}
	cfg.SFTP.PasswordFile, err = secrets.ExpandEnvStrict(cfg.SFTP.PasswordFile)
	if err != nil {
		return nil, fmt.Errorf("sftp.password_file: %w", err)
	}
	cfg.SFTP.PassphraseFile, err = secrets.ExpandEnvStrict(cfg.SFTP.PassphraseFile)
	if err != nil {
		return nil, fmt.Errorf("sftp.passphrase_file: %w", err)
	}

	cfg.configPath = path
	cfg.Name = strings.TrimSpace(cfg.Name)
	cfg.LocalPath = ExpandHome(cfg.LocalPath)
	cfg.SFTP.KeyPath = ExpandHome(cfg.SFTP.KeyPath)
	cfg.SFTP.PasswordFile = ExpandHome(cfg.SFTP.PasswordFile)
	cfg.SFTP.PassphraseFile = ExpandHome(cfg.SFTP.PassphraseFile)
	if cfg.StatePath == "" {
		cfg.StatePath = ExpandHome("~/.local/share/sftpsync/manifest.json")
	} else {
		cfg.StatePath = ExpandHome(cfg.StatePath)
	}

	return cfg, cfg.validate()
}

func (c *Config) validate() error {
	if c.SFTP.Host == "" {
		return fmt.Errorf("sftp.host is required")
	}
	if c.SFTP.User == "" {
		return fmt.Errorf("sftp.user is required")
	}
	if c.SFTP.RemotePath == "" {
		return fmt.Errorf("sftp.remote_path is required")
	}
	if (c.SFTP.Password != "" && (c.SFTP.PasswordFile != "" || c.SFTP.PasswordKeychain != "")) ||
		(c.SFTP.PasswordFile != "" && c.SFTP.PasswordKeychain != "") {
		return fmt.Errorf("sftp: set only one of password, password_file, password_keychain")
	}
	if c.SFTP.PassphraseFile != "" && c.SFTP.PassphraseKeychain != "" {
		return fmt.Errorf("sftp: set only one of passphrase_file, passphrase_keychain")
	}
	if c.LocalPath == "" {
		return fmt.Errorf("local_path is required")
	}
	if c.Sync.Workers <= 0 {
		c.Sync.Workers = 4
	}
	if c.Sync.Interval <= 0 {
		return fmt.Errorf("sync.interval must be greater than zero")
	}
	since, sinceSet, err := parseDateBound(c.Sync.Since, false)
	if err != nil {
		return fmt.Errorf("sync.since: %w", err)
	}
	until, untilSet, err := parseDateBound(c.Sync.Until, true)
	if err != nil {
		return fmt.Errorf("sync.until: %w", err)
	}
	if sinceSet && untilSet && since.After(until) {
		return fmt.Errorf("sync.since must not be after sync.until")
	}
	if c.Sync.FolderStructure == "" {
		c.Sync.FolderStructure = "none"
	}
	switch c.Sync.FolderStructure {
	case "none", "year", "year_month", "year_month_day":
	default:
		return fmt.Errorf("sync.folder_structure must be one of: none, year, year_month, year_month_day")
	}
	if c.Sync.CollisionPolicy == "" {
		// Renaming is the only policy that cannot lose a photo: it neither
		// overwrites an unrelated file nor leaves one unsynced, so it is the
		// default for configs that predate the option.
		c.Sync.CollisionPolicy = CollisionRename
	}
	switch c.Sync.CollisionPolicy {
	case CollisionError, CollisionSkip, CollisionRename:
	default:
		return fmt.Errorf("sync.collision_policy must be one of: %s, %s, %s",
			CollisionError, CollisionSkip, CollisionRename)
	}
	if c.Sync.MaxAttempts == 0 {
		// Three attempts survives a brief interruption without holding a worker
		// on a dead server for long.
		c.Sync.MaxAttempts = 3
	}
	if c.Sync.MaxAttempts < 1 || c.Sync.MaxAttempts > 10 {
		return fmt.Errorf("sync.max_attempts must be between 1 and 10")
	}
	if c.Sync.Verify == "" {
		// Trusting the manifest's modification time and size costs nothing extra
		// and is what every sync before this option did.
		c.Sync.Verify = VerifySize
	}
	switch c.Sync.Verify {
	case VerifySize, VerifySHA256:
	default:
		return fmt.Errorf("sync.verify must be one of: %s, %s", VerifySize, VerifySHA256)
	}
	if c.Sync.GroupSidecars == nil {
		defaultGroupSidecars := true
		c.Sync.GroupSidecars = &defaultGroupSidecars
	}
	if c.Sync.MaxBytesPerSec < 0 {
		return fmt.Errorf("sync.max_bytes_per_sec must not be negative")
	}
	if c.Sync.QuietHours != nil {
		if _, _, _, err := c.Sync.QuietHours.Parse(); err != nil {
			return err
		}
		if c.Sync.QuietHours.Timezone == "" {
			c.Sync.QuietHours.Timezone = "UTC"
		}
	}
	for i, pattern := range c.Sync.Include {
		if _, err := compileGlob(pattern); err != nil {
			return fmt.Errorf("sync.include[%d] %q: %w", i, pattern, err)
		}
	}
	for i, pattern := range c.Sync.Exclude {
		if _, err := compileGlob(pattern); err != nil {
			return fmt.Errorf("sync.exclude[%d] %q: %w", i, pattern, err)
		}
	}
	return nil
}

// Warnings reports security issues without including secret values.
func (c *Config) Warnings() []string {
	var warnings []string
	if c.SFTP.Password != "" && !c.passwordFromEnv {
		warnings = append(warnings, "sftp.password is set as plaintext; use ${ENV_VAR}, sftp.password_file, or sftp.password_keychain")
	}
	if c.configPath != "" {
		warnings = append(warnings, CheckFilePermissions(c.configPath)...)
	}
	return warnings
}

// CheckFilePermissions warns when path is accessible by group or other users.
func CheckFilePermissions(path string) []string {
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm()&0o077 == 0 {
		return nil
	}
	return []string{fmt.Sprintf("%s has permissions %04o; run chmod 600 %s to restrict access", path, info.Mode().Perm(), path)}
}

// ExpandHome replaces a leading ~ with the current user's home directory.
func ExpandHome(path string) string {
	if len(path) == 0 || path[0] != '~' {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return home + path[1:]
}

// MatchesMTime reports whether mtime falls within the configured sync bounds.
func (c *Config) MatchesMTime(mtime time.Time) bool {
	since, sinceSet, err := parseDateBound(c.Sync.Since, false)
	if err != nil {
		return false
	}
	until, untilSet, err := parseDateBound(c.Sync.Until, true)
	if err != nil {
		return false
	}
	if !sinceSet && !untilSet {
		return true
	}
	return (!sinceSet || !mtime.Before(since)) && (!untilSet || !mtime.After(until))
}

// MatchesPath reports whether remotePath passes the sync filters: exclude wins
// over include, which wins over the extension allowlist.
func (c *Config) MatchesPath(remotePath string) bool {
	rel := c.relativeRemotePath(remotePath)
	excludes, err := compileGlobs(c.Sync.Exclude)
	if err != nil {
		return false
	}
	if len(excludes) > 0 && matchesAnyGlob(excludes, rel) {
		return false
	}
	includes, err := compileGlobs(c.Sync.Include)
	if err != nil {
		return false
	}
	if len(includes) > 0 && !matchesAnyGlob(includes, rel) {
		return false
	}
	if len(c.Sync.Extensions) > 0 {
		ext := strings.ToLower(path.Ext(rel))
		for _, allowed := range c.Sync.Extensions {
			if strings.ToLower(allowed) == ext {
				return true
			}
		}
		return false
	}
	return true
}

func (c *Config) relativeRemotePath(remotePath string) string {
	rel := normalizeGlobPath(remotePath)
	root := strings.TrimSuffix(normalizeGlobPath(c.SFTP.RemotePath), "/")
	if root == "" {
		return rel
	}
	if rel == root {
		return ""
	}
	if strings.HasPrefix(rel, root+"/") {
		return strings.TrimPrefix(rel, root+"/")
	}
	return rel
}

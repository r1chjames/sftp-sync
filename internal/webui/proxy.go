package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/r1chjames/sftp-sync/internal/config"
	"github.com/r1chjames/sftp-sync/internal/daemon"
	"github.com/r1chjames/sftp-sync/internal/syncer"
	"gopkg.in/yaml.v3"
)

const (
	defaultActiveInterval = time.Second
	defaultIdleInterval   = 30 * time.Second

	maxConfigBody  = 1 << 20
	maxRequestSize = 1 << 20
	maxLogLines    = 5000
	defaultLogTail = 100
)

var (
	defaultGOOS = runtime.GOOS

	errPlaintextPassword = errors.New("sftp.password is not allowed in the Web UI; use password_file, password_keychain, or ssh-agent")
	errOutsideConfigDir  = errors.New("config_path is outside the configs directory")
)

type proxy struct {
	baseURL        string
	client         *http.Client
	configDir      string
	logPath        string
	version        string
	dryRun         func(context.Context, *config.Config) syncer.DryRunResult
	runCommand     func(context.Context, string, ...string) error
	goos           string
	activeInterval time.Duration
	idleInterval   time.Duration
}

func newProxy(opts Options) *proxy {
	p := &proxy{
		baseURL:        opts.DaemonBaseURL,
		client:         opts.DaemonClient,
		configDir:      opts.ConfigDir,
		logPath:        opts.LogPath,
		version:        opts.Version,
		dryRun:         opts.DryRun,
		runCommand:     opts.RunCommand,
		goos:           opts.GOOS,
		activeInterval: opts.ActiveInterval,
		idleInterval:   opts.IdleInterval,
	}
	if p.dryRun == nil {
		p.dryRun = func(ctx context.Context, cfg *config.Config) syncer.DryRunResult {
			return syncer.NewDryRunner().DryRun(ctx, cfg)
		}
	}
	if p.runCommand == nil {
		p.runCommand = func(ctx context.Context, name string, args ...string) error {
			return exec.CommandContext(ctx, name, args...).Run()
		}
	}
	return p
}

func unixSocketClient() *http.Client {
	socketPath := daemon.SocketPath()
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socketPath)
			},
		},
	}
}

func (p *proxy) daemonRequest(ctx context.Context, method, path string, body []byte, contentType string) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.baseURL+path, reader)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return p.client.Do(req)
}

func (p *proxy) forward(w http.ResponseWriter, r *http.Request, method, path string, body []byte, contentType string) {
	resp, err := p.daemonRequest(r.Context(), method, path, body, contentType)
	if err != nil {
		http.Error(w, "cannot reach daemon: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func copyDaemonResponse(w http.ResponseWriter, resp *http.Response) {
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func writeDaemonBodyError(w http.ResponseWriter, status int, body []byte) {
	msg := strings.TrimSpace(string(body))
	if msg == "" {
		msg = http.StatusText(status)
	}
	http.Error(w, msg, status)
}

func daemonPathJob(id string) string {
	return "/jobs/" + url.PathEscape(id)
}

func (p *proxy) handleListJobs(w http.ResponseWriter, r *http.Request) {
	p.forward(w, r, http.MethodGet, "/jobs", nil, "")
}

func (p *proxy) handleAddJob(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, maxRequestSize+1))
	if err != nil {
		http.Error(w, "read body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if len(data) > maxRequestSize {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	var req struct {
		ConfigPath string `json:"config_path"`
	}
	if err := json.Unmarshal(data, &req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	path := strings.TrimSpace(req.ConfigPath)
	if path == "" {
		http.Error(w, "config_path is required", http.StatusBadRequest)
		return
	}
	if !filepath.IsAbs(path) {
		http.Error(w, "config_path must be absolute", http.StatusBadRequest)
		return
	}
	clean := filepath.Clean(path)
	if err := p.checkConfigPath(clean); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errOutsideConfigDir) {
			status = http.StatusForbidden
		}
		http.Error(w, err.Error(), status)
		return
	}
	body, _ := json.Marshal(map[string]string{"config_path": clean})
	p.forward(w, r, http.MethodPost, "/jobs", body, "application/json")
}

// checkConfigPath ensures a path is an existing file confined to the configs
// directory after resolving symlinks.
func (p *proxy) checkConfigPath(path string) error {
	dir, err := p.resolvedConfigDir()
	if err != nil {
		return fmt.Errorf("resolve configs directory: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("config_path does not exist")
		}
		return fmt.Errorf("resolve config_path: %w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return fmt.Errorf("stat config_path: %w", err)
	}
	if info.IsDir() {
		return fmt.Errorf("config_path must be a file")
	}
	rel, err := filepath.Rel(dir, resolved)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return errOutsideConfigDir
	}
	return nil
}

func (p *proxy) resolvedConfigDir() (string, error) {
	abs, err := filepath.Abs(p.configDir)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil {
		return resolved, nil
	}
	if os.IsNotExist(err) {
		return filepath.Clean(abs), nil
	}
	return "", err
}

func (p *proxy) handleGetJob(w http.ResponseWriter, r *http.Request) {
	p.forward(w, r, http.MethodGet, daemonPathJob(r.PathValue("id")), nil, "")
}

func (p *proxy) handleRemoveJob(w http.ResponseWriter, r *http.Request) {
	p.forward(w, r, http.MethodDelete, daemonPathJob(r.PathValue("id")), nil, "")
}

func (p *proxy) handleJobAction(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p.forward(w, r, http.MethodPost, daemonPathJob(r.PathValue("id"))+"/"+action, nil, "")
	}
}

func (p *proxy) handleReloadJob(w http.ResponseWriter, r *http.Request) {
	p.forward(w, r, http.MethodPost, daemonPathJob(r.PathValue("id"))+"/reload", nil, "")
}

func (p *proxy) handleJobHistory(w http.ResponseWriter, r *http.Request) {
	q := url.Values{}
	for _, key := range []string{"outcome", "limit", "cursor"} {
		if value := r.URL.Query().Get(key); value != "" {
			q.Set(key, value)
		}
	}
	target := daemonPathJob(r.PathValue("id")) + "/history"
	if encoded := q.Encode(); encoded != "" {
		target += "?" + encoded
	}
	p.forward(w, r, http.MethodGet, target, nil, "")
}

func (p *proxy) handleUpdateJobConfig(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, maxConfigBody+1))
	if err != nil {
		http.Error(w, "read config body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if len(data) > maxConfigBody {
		http.Error(w, "config body too large", http.StatusRequestEntityTooLarge)
		return
	}
	if len(bytes.TrimSpace(data)) == 0 {
		http.Error(w, "config body is empty", http.StatusBadRequest)
		return
	}
	if err := rejectPlaintextPasswordYAML(data); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if _, err := validateTempConfig(data); err != nil {
		http.Error(w, "invalid config: "+err.Error(), http.StatusBadRequest)
		return
	}
	id := r.PathValue("id")
	merged := data
	job, err := p.fetchJob(r.Context(), id)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	if job.ConfigPath != "" && filepath.IsAbs(job.ConfigPath) {
		if existing, readErr := os.ReadFile(job.ConfigPath); readErr == nil {
			preserved, mergeErr := preserveSecretRefs(data, existing)
			if mergeErr != nil {
				http.Error(w, "invalid config: "+mergeErr.Error(), http.StatusBadRequest)
				return
			}
			if preserved != nil {
				merged = preserved
			}
		}
	}
	if !bytes.Equal(merged, data) {
		if _, err := validateTempConfig(merged); err != nil {
			http.Error(w, "invalid config: "+err.Error(), http.StatusBadRequest)
			return
		}
	}
	p.forward(w, r, http.MethodPut, daemonPathJob(id)+"/config", merged, "application/x-yaml")
}

func rejectPlaintextPasswordYAML(data []byte) error {
	var raw struct {
		SFTP struct {
			Password string `yaml:"password"`
		} `yaml:"sftp"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("invalid YAML: %w", err)
	}
	if raw.SFTP.Password != "" {
		return errPlaintextPassword
	}
	return nil
}

// secretRefKeys are credential references the browser never needs to clear by
// omission. An omitted key preserves the existing value; an explicit empty
// string clears it.
var secretRefKeys = []string{"key_path", "password_file", "password_keychain", "passphrase_file", "passphrase_keychain"}

// preserveSecretRefs copies secret-reference fields from the existing raw YAML
// into incoming when the incoming sftp mapping omits them. It returns nil when
// nothing was added so callers can forward the original bytes unchanged.
func preserveSecretRefs(incoming, existing []byte) ([]byte, error) {
	if len(bytes.TrimSpace(existing)) == 0 {
		return nil, nil
	}
	var inDoc, exDoc yaml.Node
	if err := yaml.Unmarshal(incoming, &inDoc); err != nil {
		return nil, fmt.Errorf("invalid YAML: %w", err)
	}
	if err := yaml.Unmarshal(existing, &exDoc); err != nil {
		return nil, nil
	}
	inSFTP := mappingChild(mappingRoot(&inDoc), "sftp")
	exSFTP := mappingChild(mappingRoot(&exDoc), "sftp")
	if inSFTP == nil || exSFTP == nil {
		return nil, nil
	}
	added := false
	for _, key := range secretRefKeys {
		if mappingChild(inSFTP, key) != nil {
			continue
		}
		value := mappingChild(exSFTP, key)
		if value == nil || value.Kind != yaml.ScalarNode || strings.TrimSpace(value.Value) == "" {
			continue
		}
		inSFTP.Content = append(inSFTP.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: value.Tag, Value: value.Value, Style: value.Style},
		)
		added = true
	}
	if !added {
		return nil, nil
	}
	out, err := yaml.Marshal(&inDoc)
	if err != nil {
		return nil, fmt.Errorf("marshal config: %w", err)
	}
	return out, nil
}

func mappingRoot(doc *yaml.Node) *yaml.Node {
	if doc == nil {
		return nil
	}
	if doc.Kind == yaml.DocumentNode {
		if len(doc.Content) == 0 {
			return nil
		}
		return doc.Content[0]
	}
	return doc
}

func mappingChild(mapping *yaml.Node, key string) *yaml.Node {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

func (p *proxy) fetchJob(ctx context.Context, id string) (daemon.JobResponse, error) {
	resp, err := p.daemonRequest(ctx, http.MethodGet, daemonPathJob(id), nil, "")
	if err != nil {
		return daemon.JobResponse{}, &upstreamError{status: http.StatusBadGateway, body: []byte("cannot reach daemon: " + err.Error()), err: err}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return daemon.JobResponse{}, &upstreamError{status: http.StatusBadGateway, body: []byte("read daemon response: " + err.Error()), err: err}
	}
	if resp.StatusCode != http.StatusOK {
		return daemon.JobResponse{}, &upstreamError{status: resp.StatusCode, body: body, err: fmt.Errorf("daemon status %d", resp.StatusCode)}
	}
	var job daemon.JobResponse
	if err := json.Unmarshal(body, &job); err != nil {
		return daemon.JobResponse{}, &upstreamError{status: http.StatusBadGateway, body: []byte("decode daemon response: " + err.Error()), err: err}
	}
	return job, nil
}

type upstreamError struct {
	status int
	body   []byte
	err    error
}

func (e *upstreamError) Error() string {
	if msg := strings.TrimSpace(string(e.body)); msg != "" {
		return msg
	}
	if e.err != nil {
		return e.err.Error()
	}
	return http.StatusText(e.status)
}

func writeUpstreamError(w http.ResponseWriter, err error) {
	var upstream *upstreamError
	if errors.As(err, &upstream) {
		writeDaemonBodyError(w, upstream.status, upstream.body)
		return
	}
	http.Error(w, err.Error(), http.StatusBadGateway)
}

func (p *proxy) handleGetJobConfig(w http.ResponseWriter, r *http.Request) {
	job, err := p.fetchJob(r.Context(), r.PathValue("id"))
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	if job.ConfigPath == "" || !filepath.IsAbs(job.ConfigPath) {
		http.Error(w, "job has no absolute config_path", http.StatusInternalServerError)
		return
	}
	raw, err := os.ReadFile(job.ConfigPath)
	if err != nil {
		http.Error(w, "read config: "+err.Error(), http.StatusInternalServerError)
		return
	}
	cfg, err := config.Load(job.ConfigPath)
	if err != nil {
		http.Error(w, "load config: "+err.Error(), http.StatusInternalServerError)
		return
	}
	// Read reference paths from the raw YAML so expanded ${ENV} values from
	// config.Load are never sent to the browser.
	var rawRefs struct {
		SFTP struct {
			Password       string `yaml:"password"`
			KeyPath        string `yaml:"key_path"`
			PasswordFile   string `yaml:"password_file"`
			PassphraseFile string `yaml:"passphrase_file"`
		} `yaml:"sftp"`
	}
	_ = yaml.Unmarshal(raw, &rawRefs)
	rawPassword := strings.TrimSpace(rawRefs.SFTP.Password)
	hasPlaintext := rawPassword != "" && !strings.Contains(rawPassword, "${")
	refs := config.SFTPConfig{
		Password:         rawRefs.SFTP.Password,
		KeyPath:          rawRefs.SFTP.KeyPath,
		PasswordFile:     rawRefs.SFTP.PasswordFile,
		PasswordKeychain: cfg.SFTP.PasswordKeychain,
		PassphraseFile:   rawRefs.SFTP.PassphraseFile,
	}
	resp := configView{
		Name: cfg.Name,
		SFTP: sftpView{
			Host:               cfg.SFTP.Host,
			Port:               cfg.SFTP.Port,
			User:               cfg.SFTP.User,
			RemotePath:         cfg.SFTP.RemotePath,
			AuthMethod:         authMethodFor(refs, hasPlaintext),
			KeyPath:            rawRefs.SFTP.KeyPath,
			PasswordFile:       rawRefs.SFTP.PasswordFile,
			PasswordKeychain:   cfg.SFTP.PasswordKeychain,
			PassphraseFile:     rawRefs.SFTP.PassphraseFile,
			PassphraseKeychain: cfg.SFTP.PassphraseKeychain,
		},
		LocalPath: cfg.LocalPath,
		Sync: syncView{
			Interval:        cfg.Sync.Interval.String(),
			Workers:         cfg.Sync.Workers,
			Extensions:      nonNilStrings(cfg.Sync.Extensions),
			Include:         nonNilStrings(cfg.Sync.Include),
			Exclude:         nonNilStrings(cfg.Sync.Exclude),
			FolderStructure: cfg.Sync.FolderStructure,
			CollisionPolicy: cfg.Sync.CollisionPolicy,
			MaxAttempts:     cfg.Sync.MaxAttempts,
			Verify:          cfg.Sync.Verify,
			GroupSidecars:   cfg.Sync.ShouldGroupSidecars(),
			MaxBytesPerSec:  cfg.Sync.MaxBytesPerSec,
			Since:           cfg.Sync.Since,
			Until:           cfg.Sync.Until,
			QuietHours:      quietHoursViewFor(cfg.Sync.QuietHours),
		},
		Warnings:             nonNilStrings(cfg.Warnings()),
		HasPlaintextPassword: hasPlaintext,
	}
	writeJSON(w, http.StatusOK, resp)
}

func authMethodFor(s config.SFTPConfig, hasPlaintext bool) string {
	switch {
	case s.PasswordKeychain != "":
		return "keychain"
	case s.PasswordFile != "":
		return "password_file"
	case s.KeyPath != "":
		return "key"
	case hasPlaintext:
		return "password"
	default:
		return "agent"
	}
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func quietHoursViewFor(q *config.QuietHoursConfig) *quietHoursPayload {
	if q == nil {
		return nil
	}
	return &quietHoursPayload{Start: q.Start, End: q.End, Timezone: q.Timezone}
}

type configView struct {
	Name                 string   `json:"name"`
	SFTP                 sftpView `json:"sftp"`
	LocalPath            string   `json:"local_path"`
	Sync                 syncView `json:"sync"`
	Warnings             []string `json:"warnings"`
	HasPlaintextPassword bool     `json:"has_plaintext_password"`
}

type sftpView struct {
	Host               string `json:"host"`
	Port               int    `json:"port"`
	User               string `json:"user"`
	RemotePath         string `json:"remote_path"`
	AuthMethod         string `json:"auth_method"`
	KeyPath            string `json:"key_path"`
	PasswordFile       string `json:"password_file"`
	PasswordKeychain   string `json:"password_keychain"`
	PassphraseFile     string `json:"passphrase_file"`
	PassphraseKeychain string `json:"passphrase_keychain"`
}

type syncView struct {
	Interval        string             `json:"interval"`
	Workers         int                `json:"workers"`
	Extensions      []string           `json:"extensions"`
	Include         []string           `json:"include"`
	Exclude         []string           `json:"exclude"`
	FolderStructure string             `json:"folder_structure"`
	CollisionPolicy string             `json:"collision_policy"`
	MaxAttempts     int                `json:"max_attempts"`
	Verify          string             `json:"verify"`
	GroupSidecars   bool               `json:"group_sidecars"`
	MaxBytesPerSec  int64              `json:"max_bytes_per_sec"`
	Since           string             `json:"since"`
	Until           string             `json:"until"`
	QuietHours      *quietHoursPayload `json:"quiet_hours"`
}

type quietHoursPayload struct {
	Start    string `json:"start" yaml:"start,omitempty"`
	End      string `json:"end" yaml:"end,omitempty"`
	Timezone string `json:"timezone,omitempty" yaml:"timezone,omitempty"`
}

type configPayload struct {
	Name      string      `json:"name"`
	SFTP      sftpPayload `json:"sftp"`
	LocalPath string      `json:"local_path"`
	Sync      syncPayload `json:"sync"`
	Overwrite bool        `json:"overwrite,omitempty"`
}

type sftpPayload struct {
	Host               string `json:"host"`
	Port               int    `json:"port"`
	User               string `json:"user"`
	RemotePath         string `json:"remote_path"`
	Password           string `json:"password"`
	PasswordFile       string `json:"password_file"`
	PasswordKeychain   string `json:"password_keychain"`
	PassphraseFile     string `json:"passphrase_file"`
	PassphraseKeychain string `json:"passphrase_keychain"`
	KeyPath            string `json:"key_path"`
}

type syncPayload struct {
	Interval        string             `json:"interval"`
	Workers         int                `json:"workers"`
	Extensions      []string           `json:"extensions"`
	Include         []string           `json:"include"`
	Exclude         []string           `json:"exclude"`
	FolderStructure string             `json:"folder_structure"`
	CollisionPolicy string             `json:"collision_policy"`
	MaxAttempts     int                `json:"max_attempts"`
	Verify          string             `json:"verify"`
	GroupSidecars   *bool              `json:"group_sidecars"`
	MaxBytesPerSec  int64              `json:"max_bytes_per_sec"`
	Since           string             `json:"since"`
	Until           string             `json:"until"`
	QuietHours      *quietHoursPayload `json:"quiet_hours"`
}

type configYAML struct {
	Name      string   `yaml:"name,omitempty"`
	SFTP      sftpYAML `yaml:"sftp"`
	LocalPath string   `yaml:"local_path"`
	Sync      syncYAML `yaml:"sync"`
}

type sftpYAML struct {
	Host               string `yaml:"host"`
	Port               int    `yaml:"port,omitempty"`
	User               string `yaml:"user"`
	PasswordFile       string `yaml:"password_file,omitempty"`
	PasswordKeychain   string `yaml:"password_keychain,omitempty"`
	PassphraseFile     string `yaml:"passphrase_file,omitempty"`
	PassphraseKeychain string `yaml:"passphrase_keychain,omitempty"`
	KeyPath            string `yaml:"key_path,omitempty"`
	RemotePath         string `yaml:"remote_path"`
}

type syncYAML struct {
	Interval        string             `yaml:"interval,omitempty"`
	Workers         int                `yaml:"workers,omitempty"`
	Extensions      []string           `yaml:"extensions,omitempty"`
	Include         []string           `yaml:"include,omitempty"`
	Exclude         []string           `yaml:"exclude,omitempty"`
	FolderStructure string             `yaml:"folder_structure,omitempty"`
	CollisionPolicy string             `yaml:"collision_policy,omitempty"`
	MaxAttempts     int                `yaml:"max_attempts,omitempty"`
	Verify          string             `yaml:"verify,omitempty"`
	GroupSidecars   *bool              `yaml:"group_sidecars,omitempty"`
	MaxBytesPerSec  int64              `yaml:"max_bytes_per_sec,omitempty"`
	Since           string             `yaml:"since,omitempty"`
	Until           string             `yaml:"until,omitempty"`
	QuietHours      *quietHoursPayload `yaml:"quiet_hours,omitempty"`
}

func (p configPayload) yamlBytes() ([]byte, error) {
	if p.SFTP.Password != "" {
		return nil, errPlaintextPassword
	}
	if p.SFTP.Port < 0 || p.SFTP.Port > 65535 {
		return nil, fmt.Errorf("sftp.port must be between 1 and 65535")
	}
	out := configYAML{
		Name: strings.TrimSpace(p.Name),
		SFTP: sftpYAML{
			Host:               strings.TrimSpace(p.SFTP.Host),
			Port:               p.SFTP.Port,
			User:               strings.TrimSpace(p.SFTP.User),
			PasswordFile:       strings.TrimSpace(p.SFTP.PasswordFile),
			PasswordKeychain:   strings.TrimSpace(p.SFTP.PasswordKeychain),
			PassphraseFile:     strings.TrimSpace(p.SFTP.PassphraseFile),
			PassphraseKeychain: strings.TrimSpace(p.SFTP.PassphraseKeychain),
			KeyPath:            strings.TrimSpace(p.SFTP.KeyPath),
			RemotePath:         strings.TrimSpace(p.SFTP.RemotePath),
		},
		LocalPath: strings.TrimSpace(p.LocalPath),
		Sync: syncYAML{
			Interval:        strings.TrimSpace(p.Sync.Interval),
			Workers:         p.Sync.Workers,
			Extensions:      p.Sync.Extensions,
			Include:         p.Sync.Include,
			Exclude:         p.Sync.Exclude,
			FolderStructure: p.Sync.FolderStructure,
			CollisionPolicy: p.Sync.CollisionPolicy,
			MaxAttempts:     p.Sync.MaxAttempts,
			Verify:          p.Sync.Verify,
			GroupSidecars:   p.Sync.GroupSidecars,
			MaxBytesPerSec:  p.Sync.MaxBytesPerSec,
			Since:           strings.TrimSpace(p.Sync.Since),
			Until:           strings.TrimSpace(p.Sync.Until),
			QuietHours:      p.Sync.QuietHours,
		},
	}
	return yaml.Marshal(out)
}

func validateTempConfig(data []byte) (*config.Config, error) {
	tmp, err := os.CreateTemp("", "sftpsync-ui-*.yaml")
	if err != nil {
		return nil, fmt.Errorf("create temp config: %w", err)
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return nil, err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	return config.Load(name)
}

func saveConfigAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".sftpsync-ui-*.yaml")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	tmpName = ""
	return nil
}

func slugify(s string) string {
	var b strings.Builder
	lastDash := true
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.TrimRight(b.String(), "-")
}

func (p *proxy) handleCreateConfig(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, maxRequestSize+1))
	if err != nil {
		http.Error(w, "read body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if len(data) > maxRequestSize {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	var payload configPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	yamlData, err := payload.yamlBytes()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	cfg, err := validateTempConfig(yamlData)
	if err != nil {
		http.Error(w, "invalid config: "+err.Error(), http.StatusBadRequest)
		return
	}

	slug := slugify(cfg.Name)
	if slug == "" {
		slug = slugify(cfg.SFTP.Host)
	}
	if slug == "" {
		slug = "job"
	}
	dir, err := filepath.Abs(p.configDir)
	if err != nil {
		http.Error(w, "resolve configs directory: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		http.Error(w, "create configs directory: "+err.Error(), http.StatusInternalServerError)
		return
	}
	path := filepath.Join(dir, slug+".yaml")
	if _, err := os.Stat(path); err == nil {
		if !payload.Overwrite {
			http.Error(w, "config already exists: "+path, http.StatusConflict)
			return
		}
	} else if !os.IsNotExist(err) {
		http.Error(w, "check config path: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if err := saveConfigAtomic(path, yamlData); err != nil {
		http.Error(w, "save config: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		ConfigPath string `json:"config_path"`
	}{ConfigPath: path})
}

type testOutput struct {
	OK                  bool                `json:"ok"`
	Valid               bool                `json:"valid"`
	ConfigPath          string              `json:"config_path"`
	Name                string              `json:"name"`
	Connected           bool                `json:"connected"`
	RemoteFiles         int                 `json:"remote_files"`
	EligibleFiles       int                 `json:"eligible_files"`
	ExcludedFiles       int                 `json:"excluded_files"`
	EligibleBytes       int64               `json:"eligible_bytes"`
	Sample              []syncer.DryRunFile `json:"sample"`
	DestinationPath     string              `json:"destination_path"`
	DestinationWritable bool                `json:"destination_writable"`
	FreeBytes           uint64              `json:"free_bytes"`
	FreeSpaceKnown      bool                `json:"free_space_known"`
	FreeSpaceSufficient bool                `json:"free_space_sufficient"`
	Warnings            []string            `json:"warnings"`
	Error               string              `json:"error"`
}

func (p *proxy) handleTestConfig(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, maxRequestSize+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, testOutput{Sample: []syncer.DryRunFile{}, Warnings: []string{}, Error: "read body: " + err.Error()})
		return
	}
	if len(data) > maxRequestSize {
		writeJSON(w, http.StatusRequestEntityTooLarge, testOutput{Sample: []syncer.DryRunFile{}, Warnings: []string{}, Error: "request body too large"})
		return
	}
	var payload configPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		writeJSON(w, http.StatusBadRequest, testOutput{Sample: []syncer.DryRunFile{}, Warnings: []string{}, Error: "invalid JSON: " + err.Error()})
		return
	}
	yamlData, err := payload.yamlBytes()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, testOutput{Sample: []syncer.DryRunFile{}, Warnings: []string{}, Error: err.Error()})
		return
	}
	cfg, err := validateTempConfig(yamlData)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, testOutput{Sample: []syncer.DryRunFile{}, Warnings: []string{}, Error: "invalid config: " + err.Error()})
		return
	}
	result := p.dryRun(r.Context(), cfg)
	out := testOutput{
		OK:                  result.OK(),
		Valid:               true,
		ConfigPath:          "",
		Name:                cfg.Name,
		Connected:           result.Connected,
		RemoteFiles:         result.RemoteFiles,
		EligibleFiles:       result.EligibleFiles,
		ExcludedFiles:       result.ExcludedFiles,
		EligibleBytes:       result.EligibleBytes,
		Sample:              nonNilSamples(result.Sample),
		DestinationPath:     result.DestinationPath,
		DestinationWritable: result.DestinationWritable,
		FreeBytes:           result.FreeBytes,
		FreeSpaceKnown:      result.FreeSpaceKnown,
		FreeSpaceSufficient: result.FreeSpaceSufficient,
		Warnings:            nonNilStrings(result.Warnings),
		Error:               result.Error,
	}
	writeJSON(w, http.StatusOK, out)
}

func nonNilSamples(in []syncer.DryRunFile) []syncer.DryRunFile {
	if in == nil {
		return []syncer.DryRunFile{}
	}
	return in
}

func (p *proxy) handleOpenDestination(w http.ResponseWriter, r *http.Request) {
	job, err := p.fetchJob(r.Context(), r.PathValue("id"))
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	path := job.LocalPath
	if strings.TrimSpace(path) == "" {
		http.Error(w, "job has no local destination", http.StatusBadRequest)
		return
	}
	if !filepath.IsAbs(path) {
		http.Error(w, "local destination is not an absolute path", http.StatusBadRequest)
		return
	}
	command := "xdg-open"
	if p.goos == "darwin" {
		command = "open"
	}
	if err := p.runCommand(r.Context(), command, path); err != nil {
		http.Error(w, "open destination: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Opened bool `json:"opened"`
	}{Opened: true})
}

type logsResponse struct {
	Path    string   `json:"path"`
	Lines   []string `json:"lines"`
	Missing bool     `json:"missing,omitempty"`
}

func (p *proxy) handleLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	lines := defaultLogTail
	if raw := q.Get("lines"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			http.Error(w, "invalid lines parameter", http.StatusBadRequest)
			return
		}
		lines = n
	}
	if lines > maxLogLines {
		lines = maxLogLines
	}
	jobID := q.Get("job")
	level := normalizeLevel(q.Get("level"))

	data, err := os.ReadFile(p.logPath)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, logsResponse{Path: p.logPath, Lines: []string{}, Missing: true})
			return
		}
		http.Error(w, "read log file: "+err.Error(), http.StatusInternalServerError)
		return
	}
	all := splitLogLines(data)
	filtered := make([]string, 0, len(all))
	for _, line := range all {
		if jobID != "" && !logMatchesJob(line, jobID) {
			continue
		}
		if level != "" && level != "all" && detectLogLevel(line) != level {
			continue
		}
		filtered = append(filtered, line)
	}
	if len(filtered) > lines {
		filtered = filtered[len(filtered)-lines:]
	}
	if filtered == nil {
		filtered = []string{}
	}
	writeJSON(w, http.StatusOK, logsResponse{Path: p.logPath, Lines: filtered})
}

func splitLogLines(content []byte) []string {
	if len(content) == 0 {
		return nil
	}
	text := strings.TrimSuffix(string(content), "\n")
	return strings.Split(text, "\n")
}

func logMatchesJob(line, jobID string) bool {
	var rec struct {
		JobID string `json:"job_id"`
	}
	if err := json.Unmarshal([]byte(line), &rec); err == nil {
		return rec.JobID == jobID
	}
	return containsLogToken(line, "job_id="+jobID) || containsLogToken(line, "job "+jobID)
}

func containsLogToken(line, token string) bool {
	for start := 0; start <= len(line)-len(token); {
		i := strings.Index(line[start:], token)
		if i < 0 {
			return false
		}
		i += start
		end := i + len(token)
		if (i == 0 || !isLogWordByte(line[i-1])) && (end == len(line) || !isLogWordByte(line[end])) {
			return true
		}
		start = i + 1
	}
	return false
}

func isLogWordByte(b byte) bool {
	return b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_'
}

func normalizeLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "", "all":
		return ""
	case "warn", "warning":
		return "warn"
	case "err", "error":
		return "error"
	case "dbg", "debug":
		return "debug"
	case "info":
		return "info"
	default:
		return strings.ToLower(strings.TrimSpace(level))
	}
}

func detectLogLevel(line string) string {
	var rec struct {
		Level string `json:"level"`
	}
	if err := json.Unmarshal([]byte(line), &rec); err == nil {
		if rec.Level == "" {
			return ""
		}
		return normalizeLevel(rec.Level)
	}
	lower := strings.ToLower(line)
	if idx := strings.Index(lower, "level="); idx >= 0 {
		rest := strings.TrimLeft(lower[idx+len("level="):], `"'`)
		if lvl := readLevelToken(rest); lvl != "" {
			return normalizeLevel(lvl)
		}
	}
	for i := 0; i < len(lower); i++ {
		if lower[i] != '[' {
			continue
		}
		end := strings.IndexByte(lower[i+1:], ']')
		if end < 0 {
			break
		}
		token := lower[i+1 : i+1+end]
		if lvl := normalizeLevel(token); lvl == "debug" || lvl == "info" || lvl == "warn" || lvl == "error" {
			return lvl
		}
	}
	return ""
}

func readLevelToken(s string) string {
	end := 0
	for end < len(s) {
		c := s[end]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			end++
			continue
		}
		break
	}
	return s[:end]
}

func (p *proxy) handleEvents(w http.ResponseWriter, r *http.Request) {
	topic := r.URL.Query().Get("topic")
	if topic == "" {
		topic = "jobs"
	}
	if topic != "jobs" {
		http.Error(w, "unsupported event topic", http.StatusBadRequest)
		return
	}
	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	send := func(event string, data []byte) {
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
		if flusher != nil {
			flusher.Flush()
		}
	}
	for {
		interval := p.idleInterval
		jobs, err := p.fetchJobs(r.Context())
		if err != nil {
			if r.Context().Err() != nil {
				return
			}
			msg := strings.ReplaceAll(err.Error(), "\n", " ")
			send("error", []byte(msg))
			interval = p.activeInterval
		} else {
			if jobs == nil {
				jobs = []daemon.JobResponse{}
			}
			if data, merr := json.Marshal(jobs); merr == nil {
				send("jobs", data)
			}
			if jobsActive(jobs) {
				interval = p.activeInterval
			}
		}
		if interval <= 0 {
			interval = defaultIdleInterval
		}
		timer := time.NewTimer(interval)
		select {
		case <-r.Context().Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func jobsActive(jobs []daemon.JobResponse) bool {
	for _, job := range jobs {
		switch job.Status.Phase {
		case "scanning", "downloading":
			return true
		}
	}
	return false
}

func (p *proxy) fetchJobs(ctx context.Context) ([]daemon.JobResponse, error) {
	resp, err := p.daemonRequest(ctx, http.MethodGet, "/jobs", nil, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(body))
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return nil, fmt.Errorf("daemon error (%d): %s", resp.StatusCode, msg)
	}
	var jobs []daemon.JobResponse
	if err := json.Unmarshal(body, &jobs); err != nil {
		return nil, fmt.Errorf("decode jobs: %w", err)
	}
	return jobs, nil
}

type proxyLister struct {
	p *proxy
}

func (l *proxyLister) ListJobs() ([]daemon.JobResponse, error) {
	return l.p.fetchJobs(context.Background())
}

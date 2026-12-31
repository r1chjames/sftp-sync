package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/r1chjames/sftp-sync/internal/config"
	"github.com/r1chjames/sftp-sync/internal/daemon"
	"github.com/r1chjames/sftp-sync/internal/syncer"
	"gopkg.in/yaml.v3"
)

func TestConfigFiltersAndDateBoundsRoundTrip(t *testing.T) {
	var mu sync.Mutex
	var cfgPath string
	fake := &fakeDaemon{serve: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/jobs/abc12345":
			mu.Lock()
			path := cfgPath
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(daemon.JobResponse{ID: "abc12345", ConfigPath: path})
		case r.Method == http.MethodPut && r.URL.Path == "/jobs/abc12345/config":
			_ = json.NewEncoder(w).Encode(daemon.JobResponse{ID: "abc12345"})
		default:
			http.NotFound(w, r)
		}
	}}
	srv, base := newWebTest(t, fake, Options{ConfigDir: filepath.Join(t.TempDir(), "jobs")})
	client, csrf, _ := createSession(t, srv, base)

	payload := `{
		"name": "Filters",
		"sftp": {"host":"example.com","port":22,"user":"me","remote_path":"/photos","key_path":"/home/me/.ssh/id_ed25519"},
		"local_path": "/tmp/dest",
		"sync": {
			"interval": "60s",
			"workers": 2,
			"extensions": [".jpg"],
			"include": ["**/*.jpg", "raw/**"],
			"exclude": ["**/private/**"],
			"since": "2023-01-01",
			"until": "2024-12-31T23:59:59Z",
			"folder_structure": "year_month",
			"collision_policy": "rename",
			"max_attempts": 3,
			"verify": "size",
			"group_sidecars": true,
			"max_bytes_per_sec": 0
		}
	}`
	resp := writeSigned(t, client, srv, csrf, http.MethodPost, base+"/api/configs", payload, nil)
	if resp.StatusCode != http.StatusCreated {
		body := readAll(t, resp)
		t.Fatalf("POST /api/configs status = %d, body = %s", resp.StatusCode, body)
	}
	var created struct {
		ConfigPath string `json:"config_path"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	mu.Lock()
	cfgPath = created.ConfigPath
	mu.Unlock()

	cfg, err := config.Load(created.ConfigPath)
	if err != nil {
		t.Fatalf("load created config: %v", err)
	}
	if strings.Join(cfg.Sync.Include, ",") != "**/*.jpg,raw/**" || strings.Join(cfg.Sync.Exclude, ",") != "**/private/**" {
		t.Fatalf("saved filters include=%v exclude=%v", cfg.Sync.Include, cfg.Sync.Exclude)
	}
	if cfg.Sync.Since != "2023-01-01" || cfg.Sync.Until != "2024-12-31T23:59:59Z" {
		t.Fatalf("saved date bounds since=%q until=%q", cfg.Sync.Since, cfg.Sync.Until)
	}

	resp = doRequest(t, client, http.MethodGet, base+"/api/jobs/abc12345/config", "", nil)
	if resp.StatusCode != http.StatusOK {
		body := readAll(t, resp)
		t.Fatalf("GET config status = %d, body = %s", resp.StatusCode, body)
	}
	var view configView
	if err := json.NewDecoder(resp.Body).Decode(&view); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if strings.Join(view.Sync.Include, ",") != "**/*.jpg,raw/**" || strings.Join(view.Sync.Exclude, ",") != "**/private/**" {
		t.Fatalf("config view filters include=%v exclude=%v", view.Sync.Include, view.Sync.Exclude)
	}
	if view.Sync.Since != "2023-01-01" || view.Sync.Until != "2024-12-31T23:59:59Z" {
		t.Fatalf("config view date bounds since=%q until=%q", view.Sync.Since, view.Sync.Until)
	}

	updated := `name: Updated
sftp:
  host: example.com
  port: 2222
  user: me
  key_path: /home/me/.ssh/id_ed25519
  remote_path: /photos2
local_path: /tmp/dest2
sync:
  interval: 5m
  workers: 3
  extensions: [".png"]
  include:
    - "**/*.png"
  exclude:
    - "**/tmp/**"
  folder_structure: year
  collision_policy: skip
  max_attempts: 2
  verify: sha256
  group_sidecars: false
  max_bytes_per_sec: 1024
  since: "2022-02-02"
  until: "2023-03-03"
  quiet_hours:
    start: "22:00"
    end: "07:00"
    timezone: Europe/London
`
	resp = writeSigned(t, client, srv, csrf, http.MethodPut, base+"/api/jobs/abc12345/config", updated, map[string]string{"Content-Type": "application/x-yaml"})
	if resp.StatusCode != http.StatusOK {
		body := readAll(t, resp)
		t.Fatalf("PUT config status = %d, body = %s", resp.StatusCode, body)
	}
	resp.Body.Close()

	var forwarded string
	for _, req := range fake.requests() {
		if req.Method == http.MethodPut && req.Path == "/jobs/abc12345/config" {
			forwarded = req.Body
		}
	}
	if forwarded == "" {
		t.Fatal("PUT config was not forwarded to daemon")
	}
	var got struct {
		Sync struct {
			Include []string `yaml:"include"`
			Exclude []string `yaml:"exclude"`
			Since   string   `yaml:"since"`
			Until   string   `yaml:"until"`
		} `yaml:"sync"`
	}
	if err := yaml.Unmarshal([]byte(forwarded), &got); err != nil {
		t.Fatalf("decode forwarded YAML: %v (%s)", err, forwarded)
	}
	if strings.Join(got.Sync.Include, ",") != "**/*.png" || strings.Join(got.Sync.Exclude, ",") != "**/tmp/**" {
		t.Fatalf("forwarded filters include=%v exclude=%v", got.Sync.Include, got.Sync.Exclude)
	}
	if got.Sync.Since != "2022-02-02" || got.Sync.Until != "2023-03-03" {
		t.Fatalf("forwarded date bounds since=%q until=%q", got.Sync.Since, got.Sync.Until)
	}
}

func TestTestConfigReportsExcludedFilesAndFilters(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	var gotCfg *config.Config
	srv, base := newWebTest(t, &fakeDaemon{}, Options{
		DryRun: func(ctx context.Context, cfg *config.Config) syncer.DryRunResult {
			gotCfg = cfg
			return syncer.DryRunResult{
				Connected:           true,
				RemoteFiles:         7,
				EligibleFiles:       4,
				ExcludedFiles:       3,
				EligibleBytes:       4096,
				Sample:              []syncer.DryRunFile{{Path: "/photos/a.jpg", Size: 2048}},
				DestinationPath:     cfg.LocalPath,
				DestinationWritable: true,
				FreeBytes:           1 << 20,
				FreeSpaceKnown:      true,
				FreeSpaceSufficient: true,
				Warnings:            []string{},
			}
		},
	})
	client, csrf, _ := createSession(t, srv, base)
	payload := `{
		"name": "Dry",
		"sftp": {"host":"example.com","user":"me","remote_path":"/photos","password_file":"/home/me/.secret"},
		"local_path": "/tmp/dest",
		"sync": {"interval":"60s","include":["**/*.jpg"],"exclude":["**/private/**"],"since":"2023-01-01","until":"2024-01-01"}
	}`
	resp := writeSigned(t, client, srv, csrf, http.MethodPost, base+"/api/test", payload, nil)
	if resp.StatusCode != http.StatusOK {
		body := readAll(t, resp)
		t.Fatalf("POST /api/test status = %d, body = %s", resp.StatusCode, body)
	}
	var out testOutput
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if out.ExcludedFiles != 3 {
		t.Fatalf("excluded_files = %d, want 3", out.ExcludedFiles)
	}
	if out.RemoteFiles != 7 || out.EligibleFiles != 4 || !out.OK {
		t.Fatalf("test output = %+v", out)
	}
	if gotCfg == nil {
		t.Fatal("dry run did not receive a config")
	}
	if strings.Join(gotCfg.Sync.Include, ",") != "**/*.jpg" || strings.Join(gotCfg.Sync.Exclude, ",") != "**/private/**" {
		t.Fatalf("dry run filters include=%v exclude=%v", gotCfg.Sync.Include, gotCfg.Sync.Exclude)
	}
	if gotCfg.Sync.Since != "2023-01-01" || gotCfg.Sync.Until != "2024-01-01" {
		t.Fatalf("dry run date bounds since=%q until=%q", gotCfg.Sync.Since, gotCfg.Sync.Until)
	}
}

func TestUpdateConfigPreservesSecretRefsWhenOmitted(t *testing.T) {
	cases := []struct {
		name     string
		existing string
		want     map[string]string
	}{
		{
			name: "file references",
			existing: `name: Existing
sftp:
  host: example.com
  user: me
  key_path: /home/me/.ssh/id_ed25519
  password_file: /home/me/.sftp-password
  passphrase_file: /home/me/.passphrase
  remote_path: /photos
local_path: /tmp/old
sync:
  interval: 60s
`,
			want: map[string]string{
				"key_path":        "/home/me/.ssh/id_ed25519",
				"password_file":   "/home/me/.sftp-password",
				"passphrase_file": "/home/me/.passphrase",
			},
		},
		{
			name: "keychain references",
			existing: `name: Existing
sftp:
  host: example.com
  user: me
  password_keychain: sftpsync/old
  passphrase_keychain: sftpsync/passphrase
  remote_path: /photos
local_path: /tmp/old
sync:
  interval: 60s
`,
			want: map[string]string{
				"password_keychain":   "sftpsync/old",
				"passphrase_keychain": "sftpsync/passphrase",
			},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			cfgPath := filepath.Join(t.TempDir(), "job.yaml")
			if err := os.WriteFile(cfgPath, []byte(tt.existing), 0o600); err != nil {
				t.Fatal(err)
			}
			fake := &fakeDaemon{serve: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/jobs/abc12345":
					_ = json.NewEncoder(w).Encode(daemon.JobResponse{ID: "abc12345", ConfigPath: cfgPath})
				case r.Method == http.MethodPut && r.URL.Path == "/jobs/abc12345/config":
					_ = json.NewEncoder(w).Encode(daemon.JobResponse{ID: "abc12345"})
				default:
					http.NotFound(w, r)
				}
			}}
			srv, base := newWebTest(t, fake, Options{})
			client, csrf, _ := createSession(t, srv, base)

			incoming := "name: Updated\nsftp:\n  host: example.com\n  user: me\n  remote_path: /photos\nlocal_path: /tmp/new\nsync:\n  interval: 60s\n"
			resp := writeSigned(t, client, srv, csrf, http.MethodPut, base+"/api/jobs/abc12345/config", incoming, map[string]string{"Content-Type": "application/x-yaml"})
			if resp.StatusCode != http.StatusOK {
				body := readAll(t, resp)
				t.Fatalf("PUT config status = %d, body = %s", resp.StatusCode, body)
			}
			resp.Body.Close()

			forwarded := lastForwardedPut(t, fake)
			var doc struct {
				SFTP struct {
					KeyPath            string `yaml:"key_path"`
					PasswordFile       string `yaml:"password_file"`
					PasswordKeychain   string `yaml:"password_keychain"`
					PassphraseFile     string `yaml:"passphrase_file"`
					PassphraseKeychain string `yaml:"passphrase_keychain"`
				} `yaml:"sftp"`
			}
			if err := yaml.Unmarshal([]byte(forwarded), &doc); err != nil {
				t.Fatalf("decode forwarded YAML: %v (%s)", err, forwarded)
			}
			got := map[string]string{
				"key_path":            doc.SFTP.KeyPath,
				"password_file":       doc.SFTP.PasswordFile,
				"password_keychain":   doc.SFTP.PasswordKeychain,
				"passphrase_file":     doc.SFTP.PassphraseFile,
				"passphrase_keychain": doc.SFTP.PassphraseKeychain,
			}
			for key, want := range tt.want {
				if got[key] != want {
					t.Fatalf("forwarded %s = %q, want %q (body %s)", key, got[key], want, forwarded)
				}
			}

			// Explicit empty values clear the references.
			cleared := `name: Updated
sftp:
  host: example.com
  user: me
  key_path: ""
  password_file: ""
  password_keychain: ""
  passphrase_file: ""
  passphrase_keychain: ""
  remote_path: /photos
local_path: /tmp/new
sync:
  interval: 60s
`
			resp = writeSigned(t, client, srv, csrf, http.MethodPut, base+"/api/jobs/abc12345/config", cleared, map[string]string{"Content-Type": "application/x-yaml"})
			if resp.StatusCode != http.StatusOK {
				body := readAll(t, resp)
				t.Fatalf("clear PUT config status = %d, body = %s", resp.StatusCode, body)
			}
			resp.Body.Close()
			forwarded = lastForwardedPut(t, fake)
			var clearedDoc struct {
				SFTP struct {
					KeyPath            string `yaml:"key_path"`
					PasswordFile       string `yaml:"password_file"`
					PasswordKeychain   string `yaml:"password_keychain"`
					PassphraseFile     string `yaml:"passphrase_file"`
					PassphraseKeychain string `yaml:"passphrase_keychain"`
				} `yaml:"sftp"`
			}
			if err := yaml.Unmarshal([]byte(forwarded), &clearedDoc); err != nil {
				t.Fatalf("decode cleared YAML: %v (%s)", err, forwarded)
			}
			if clearedDoc.SFTP.KeyPath != "" || clearedDoc.SFTP.PasswordFile != "" || clearedDoc.SFTP.PasswordKeychain != "" ||
				clearedDoc.SFTP.PassphraseFile != "" || clearedDoc.SFTP.PassphraseKeychain != "" {
				t.Fatalf("explicit empty refs were not cleared: %s", forwarded)
			}
		})
	}
}

func TestUpdateConfigRejectsPlaintextPassword(t *testing.T) {
	fake := &fakeDaemon{serve: func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}}
	srv, base := newWebTest(t, fake, Options{})
	client, csrf, _ := createSession(t, srv, base)
	secret := "smoke-plaintext-secret"
	body := "name: Bad\nsftp:\n  host: example.com\n  user: me\n  password: " + secret + "\n  remote_path: /photos\nlocal_path: /tmp/dest\nsync:\n  interval: 60s\n"
	resp := writeSigned(t, client, srv, csrf, http.MethodPut, base+"/api/jobs/abc12345/config", body, map[string]string{"Content-Type": "application/x-yaml"})
	if resp.StatusCode != http.StatusBadRequest {
		readAll(t, resp)
		t.Fatalf("plaintext password PUT status = %d, want 400", resp.StatusCode)
	}
	got := readAll(t, resp)
	if !strings.Contains(got, "password") || strings.Contains(got, secret) {
		t.Fatalf("plaintext password error body = %q", got)
	}
	if reqs := fake.requests(); len(reqs) != 0 {
		t.Fatalf("plaintext password PUT reached daemon: %+v", reqs)
	}
}

func lastForwardedPut(t *testing.T, fake *fakeDaemon) string {
	t.Helper()
	var forwarded string
	for _, req := range fake.requests() {
		if req.Method == http.MethodPut && req.Path == "/jobs/abc12345/config" {
			forwarded = req.Body
		}
	}
	if forwarded == "" {
		t.Fatal("PUT config was not forwarded to daemon")
	}
	return forwarded
}

func TestEmbeddedWizardAssetServedCleanly(t *testing.T) {
	_, base := newWebTest(t, &fakeDaemon{}, Options{})
	resp := doRequest(t, http.DefaultClient, http.MethodGet, base+"/assets/wizard.js", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /assets/wizard.js status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Fatalf("wizard.js Content-Type = %q, want text/javascript", ct)
	}
	assertSecurityHeaders(t, resp, false)
	body := readAll(t, resp)
	for _, forbidden := range []string{
		"http://", "https://", "innerHTML", "outerHTML", "insertAdjacentHTML",
		"eval(", "new Function", `type="password"`, `type: "password"`,
	} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("wizard.js contains forbidden %q", forbidden)
		}
	}
	for _, want := range []string{
		"ssh-agent", "password_file", "password_keychain", "key_path",
		"include", "exclude", "excluded_files", "/api/test", "/api/configs",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("wizard.js missing %q", want)
		}
	}

	resp = doRequest(t, http.DefaultClient, http.MethodGet, base+"/assets/app.js", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /assets/app.js status = %d, want 200", resp.StatusCode)
	}
	appJS := readAll(t, resp)
	for _, want := range []string{"./wizard.js", "#token=", "/api/session"} {
		if !strings.Contains(appJS, want) {
			t.Fatalf("app.js missing %q", want)
		}
	}
}

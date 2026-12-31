package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/r1chjames/sftp-sync/internal/config"
	"github.com/r1chjames/sftp-sync/internal/daemon"
	"github.com/r1chjames/sftp-sync/internal/doctor"
	"github.com/r1chjames/sftp-sync/internal/state"
	"github.com/r1chjames/sftp-sync/internal/syncer"
)

type recordedRequest struct {
	Method      string
	Path        string
	RawQuery    string
	ContentType string
	Body        string
}

type fakeDaemon struct {
	mu    sync.Mutex
	reqs  []recordedRequest
	serve func(w http.ResponseWriter, r *http.Request)
}

func (f *fakeDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.reqs = append(f.reqs, recordedRequest{
		Method:      r.Method,
		Path:        r.URL.Path,
		RawQuery:    r.URL.RawQuery,
		ContentType: r.Header.Get("Content-Type"),
		Body:        string(body),
	})
	f.mu.Unlock()
	r.Body = io.NopCloser(bytes.NewReader(body))
	if f.serve != nil {
		f.serve(w, r)
		return
	}
	http.NotFound(w, r)
}

func (f *fakeDaemon) requests() []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedRequest, len(f.reqs))
	copy(out, f.reqs)
	return out
}

func newWebTest(t *testing.T, fake *fakeDaemon, opts Options) (*Server, string) {
	t.Helper()
	if fake != nil {
		ds := httptest.NewServer(fake)
		t.Cleanup(ds.Close)
		if opts.DaemonBaseURL == "" {
			opts.DaemonBaseURL = ds.URL
		}
		if opts.DaemonClient == nil {
			opts.DaemonClient = ds.Client()
		}
	}
	if opts.ConfigDir == "" {
		opts.ConfigDir = filepath.Join(t.TempDir(), "configs")
	}
	if opts.LogPath == "" {
		opts.LogPath = filepath.Join(t.TempDir(), "sftpsyncd.log")
	}
	if opts.GOOS == "" {
		opts.GOOS = "linux"
	}
	if opts.RunCommand == nil {
		opts.RunCommand = func(context.Context, string, ...string) error { return nil }
	}
	srv, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	httpSrv := &http.Server{Handler: srv.Handler()}
	go func() {
		_ = httpSrv.Serve(ln)
	}()
	t.Cleanup(func() {
		_ = httpSrv.Close()
	})
	return srv, "http://" + ln.Addr().String()
}

func createSession(t *testing.T, srv *Server, base string) (*http.Client, string, *http.Cookie) {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	body := strings.NewReader(`{"token":"` + srv.bootstrap + `"}`)
	req, err := http.NewRequest(http.MethodPost, base+"/api/session", body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", srv.origin)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /api/session status = %d, body = %s", resp.StatusCode, data)
	}
	var out struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.CSRFToken == "" {
		t.Fatal("csrf_token is empty")
	}
	var sessionCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookieName {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatalf("no %s cookie in response: %v", sessionCookieName, resp.Cookies())
	}
	return client, out.CSRFToken, sessionCookie
}

func doRequest(t *testing.T, client *http.Client, method, target string, body string, headers map[string]string) *http.Response {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, target, reader)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func signedHeaders(srv *Server, csrf string) map[string]string {
	return map[string]string{
		"Origin":       srv.origin,
		"X-CSRF-Token": csrf,
	}
}

func writeSigned(t *testing.T, client *http.Client, srv *Server, csrf, method, target, body string, extra map[string]string) *http.Response {
	t.Helper()
	headers := signedHeaders(srv, csrf)
	if body != "" {
		headers["Content-Type"] = "application/json"
	}
	for k, v := range extra {
		if v == "" {
			delete(headers, k)
		} else {
			headers[k] = v
		}
	}
	return doRequest(t, client, method, target, body, headers)
}

func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func assertSecurityHeaders(t *testing.T, resp *http.Response, wantNoStore bool) {
	t.Helper()
	if got := resp.Header.Get("Content-Security-Policy"); got != contentSecurityPolicy {
		t.Fatalf("CSP = %q, want %q", got, contentSecurityPolicy)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := resp.Header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("Referrer-Policy = %q, want no-referrer", got)
	}
	if got := resp.Header.Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("X-Frame-Options = %q, want DENY", got)
	}
	if wantNoStore {
		if got := resp.Header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", got)
		}
	}
}

func TestListenBindsLoopbackOnlyAndURLUsesFragment(t *testing.T) {
	srv, err := New(Options{Port: 0, Version: "v1.2.3"})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := srv.Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener addr = %T, want *net.TCPAddr", ln.Addr())
	}
	if !addr.IP.IsLoopback() || addr.IP.String() != "127.0.0.1" {
		t.Fatalf("listener IP = %s, want 127.0.0.1", addr.IP)
	}
	if srv.Port() != addr.Port {
		t.Fatalf("Port() = %d, want %d", srv.Port(), addr.Port)
	}
	wantPrefix := "http://127.0.0.1:" + strconv.Itoa(addr.Port) + "/#token="
	got := srv.URL()
	if !strings.HasPrefix(got, wantPrefix) {
		t.Fatalf("URL() = %q, want prefix %q", got, wantPrefix)
	}
	if strings.Contains(got, "?") {
		t.Fatalf("URL() = %q, must not use a query string", got)
	}
	token := strings.TrimPrefix(got, wantPrefix)
	if len(token) < 32 {
		t.Fatalf("bootstrap token length = %d, want >= 32", len(token))
	}
}

func TestHostMismatchRejected(t *testing.T) {
	srv, base := newWebTest(t, &fakeDaemon{}, Options{})
	for _, path := range []string{"/", "/api/session", "/assets/app.js"} {
		req, err := http.NewRequest(http.MethodGet, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "evil.example"
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("GET %s with bad Host status = %d, want 403", path, resp.StatusCode)
		}
		assertSecurityHeaders(t, resp, strings.HasPrefix(path, "/api/"))
		resp.Body.Close()
	}
	// Both origin and host mismatch still rejected on the write exception.
	req, _ := http.NewRequest(http.MethodPost, base+"/api/session", strings.NewReader(`{"token":"x"}`))
	req.Host = srv.host + ".evil"
	req.Header.Set("Origin", srv.origin)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST /api/session with bad Host status = %d, want 403", resp.StatusCode)
	}
}

func TestSessionBootstrapExchangeCookieAndReuse(t *testing.T) {
	srv, base := newWebTest(t, &fakeDaemon{}, Options{})
	token := srv.bootstrap
	if token == "" || len(token) < 40 {
		t.Fatalf("bootstrap token = %q, want at least 32 bytes base64url", token)
	}

	// A token in the query string must never be accepted.
	resp := doRequest(t, http.DefaultClient, http.MethodPost, base+"/api/session?token="+token, "", map[string]string{"Origin": srv.origin})
	if resp.StatusCode == http.StatusOK {
		t.Fatal("query-string bootstrap token was accepted")
	}
	resp.Body.Close()

	// Missing Origin is rejected and does not consume the token.
	resp = doRequest(t, http.DefaultClient, http.MethodPost, base+"/api/session", `{"token":"`+token+`"}`, map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST /api/session without Origin status = %d, want 403", resp.StatusCode)
	}
	resp.Body.Close()

	client, csrf, cookie := createSession(t, srv, base)
	if cookie.Name != sessionCookieName || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" || cookie.Secure {
		t.Fatalf("cookie = %+v, want HttpOnly SameSite=Strict Path=/ and no Secure", cookie)
	}
	if csrf == "" {
		t.Fatal("csrf token empty")
	}

	// The single-use bootstrap token is rejected on reuse.
	resp = doRequest(t, http.DefaultClient, http.MethodPost, base+"/api/session", `{"token":"`+token+`"}`, map[string]string{"Content-Type": "application/json", "Origin": srv.origin})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("reused bootstrap status = %d, want 401", resp.StatusCode)
	}
	assertSecurityHeaders(t, resp, true)
	resp.Body.Close()

	// GET /api/session restores the CSRF token from the cookie.
	resp = doRequest(t, client, http.MethodGet, base+"/api/session", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/session status = %d, want 200", resp.StatusCode)
	}
	var out struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if out.CSRFToken != csrf {
		t.Fatalf("GET /api/session csrf = %q, want %q", out.CSRFToken, csrf)
	}

	// Missing cookie returns 401.
	resp = doRequest(t, http.DefaultClient, http.MethodGet, base+"/api/session", "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /api/session without cookie status = %d, want 401", resp.StatusCode)
	}
	assertSecurityHeaders(t, resp, true)
	resp.Body.Close()

	// Authorization: Bearer exchange works on a fresh server.
	srv2, base2 := newWebTest(t, &fakeDaemon{}, Options{})
	resp = doRequest(t, http.DefaultClient, http.MethodPost, base2+"/api/session", "", map[string]string{
		"Authorization": "Bearer " + srv2.bootstrap,
		"Origin":        srv2.origin,
	})
	if resp.StatusCode != http.StatusOK {
		body := readAll(t, resp)
		t.Fatalf("Bearer exchange status = %d, body = %s", resp.StatusCode, body)
	}
	resp.Body.Close()
}

func TestBootstrapTokenRejectsWrongTokenAndOrigin(t *testing.T) {
	srv, base := newWebTest(t, &fakeDaemon{}, Options{})
	resp := doRequest(t, http.DefaultClient, http.MethodPost, base+"/api/session", `{"token":"wrong"}`, map[string]string{
		"Content-Type": "application/json",
		"Origin":       srv.origin,
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", resp.StatusCode)
	}
	resp.Body.Close()

	resp = doRequest(t, http.DefaultClient, http.MethodPost, base+"/api/session", `{"token":"`+srv.bootstrap+`"}`, map[string]string{
		"Content-Type": "application/json",
		"Origin":       "http://127.0.0.1:1",
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong origin status = %d, want 403", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestWriteRoutesRequireSessionOriginAndCSRF(t *testing.T) {
	fake := &fakeDaemon{serve: func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}}
	srv, base := newWebTest(t, fake, Options{})
	client, csrf, _ := createSession(t, srv, base)

	// Missing session -> 401.
	noSession := &http.Client{}
	resp := doRequest(t, noSession, http.MethodPost, base+"/api/jobs", `{"config_path":"/x"}`, signedHeaders(srv, csrf))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("POST without session status = %d, want 401", resp.StatusCode)
	}
	resp.Body.Close()

	cases := []struct {
		name    string
		request func() *http.Request
	}{
		{
			name: "POST missing origin",
			request: func() *http.Request {
				req, _ := http.NewRequest(http.MethodPost, base+"/api/configs", strings.NewReader(`{}`))
				req.Header.Set("X-CSRF-Token", csrf)
				return req
			},
		},
		{
			name: "POST wrong origin",
			request: func() *http.Request {
				req, _ := http.NewRequest(http.MethodPost, base+"/api/configs", strings.NewReader(`{}`))
				req.Header.Set("Origin", "http://evil.example")
				req.Header.Set("X-CSRF-Token", csrf)
				return req
			},
		},
		{
			name: "POST missing csrf",
			request: func() *http.Request {
				req, _ := http.NewRequest(http.MethodPost, base+"/api/configs", strings.NewReader(`{}`))
				req.Header.Set("Origin", srv.origin)
				return req
			},
		},
		{
			name: "POST wrong csrf",
			request: func() *http.Request {
				req, _ := http.NewRequest(http.MethodPost, base+"/api/configs", strings.NewReader(`{}`))
				req.Header.Set("Origin", srv.origin)
				req.Header.Set("X-CSRF-Token", "wrong")
				return req
			},
		},
		{
			name: "PUT missing csrf",
			request: func() *http.Request {
				req, _ := http.NewRequest(http.MethodPut, base+"/api/jobs/abc12345/config", strings.NewReader("name: x"))
				req.Header.Set("Origin", srv.origin)
				return req
			},
		},
		{
			name: "DELETE wrong origin",
			request: func() *http.Request {
				req, _ := http.NewRequest(http.MethodDelete, base+"/api/jobs/abc12345", nil)
				req.Header.Set("Origin", "http://127.0.0.1:9999")
				req.Header.Set("X-CSRF-Token", csrf)
				return req
			},
		},
		{
			name: "DELETE wrong csrf",
			request: func() *http.Request {
				req, _ := http.NewRequest(http.MethodDelete, base+"/api/jobs/abc12345", nil)
				req.Header.Set("Origin", srv.origin)
				req.Header.Set("X-CSRF-Token", "wrong")
				return req
			},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := client.Do(tt.request())
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				body, _ := io.ReadAll(resp.Body)
				t.Fatalf("status = %d, want 403 (body %s)", resp.StatusCode, body)
			}
			assertSecurityHeaders(t, resp, true)
		})
	}
	if reqs := fake.requests(); len(reqs) != 0 {
		t.Fatalf("daemon was contacted despite auth failures: %+v", reqs)
	}
}

func TestUnallowlistedAndShutdownRoutes(t *testing.T) {
	fake := &fakeDaemon{serve: func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}}
	srv, base := newWebTest(t, fake, Options{})
	client, csrf, _ := createSession(t, srv, base)

	resp := writeSigned(t, client, srv, csrf, http.MethodPost, base+"/api/shutdown", "", nil)
	if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/shutdown status = %d, want 404/405", resp.StatusCode)
	}
	resp.Body.Close()

	resp = doRequest(t, client, http.MethodGet, base+"/api/shutdown", "", nil)
	if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/shutdown status = %d, want 404/405", resp.StatusCode)
	}
	resp.Body.Close()

	resp = doRequest(t, client, http.MethodPost, base+"/api/unknown", "", signedHeaders(srv, csrf))
	if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/unknown status = %d, want 404/405", resp.StatusCode)
	}
	resp.Body.Close()

	resp = doRequest(t, client, http.MethodGet, base+"/api/configs", "", nil)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/configs status = %d, want 405", resp.StatusCode)
	}
	resp.Body.Close()

	for _, req := range fake.requests() {
		if req.Path == "/shutdown" {
			t.Fatalf("shutdown was proxied to daemon: %+v", req)
		}
	}
}

func TestSecurityHeadersAndStaticAssets(t *testing.T) {
	_, base := newWebTest(t, &fakeDaemon{}, Options{})
	resp := doRequest(t, http.DefaultClient, http.MethodGet, base+"/", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", resp.StatusCode)
	}
	assertSecurityHeaders(t, resp, false)
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("index Content-Type = %q, want text/html", ct)
	}
	index := readAll(t, resp)
	if !strings.Contains(index, `<div class="app-shell">`) {
		t.Fatalf("index.html missing app shell:\n%s", index)
	}
	if strings.Contains(index, "https://") || strings.Contains(index, "http://") {
		t.Fatalf("index.html references external resources:\n%s", index)
	}

	assets := []struct {
		path string
		ct   string
	}{
		{"/assets/app.css", "text/css"},
		{"/assets/app.js", "text/javascript"},
		{"/assets/logo-mark.svg", "image/svg+xml"},
		{"/favicon.ico", "image/svg+xml"},
	}
	var css, js string
	for _, asset := range assets {
		resp = doRequest(t, http.DefaultClient, http.MethodGet, base+asset.path, "", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", asset.path, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, asset.ct) {
			t.Fatalf("GET %s Content-Type = %q, want %q", asset.path, ct, asset.ct)
		}
		assertSecurityHeaders(t, resp, false)
		body := readAll(t, resp)
		if asset.path == "/assets/app.css" {
			css = body
		}
		if asset.path == "/assets/app.js" {
			js = body
		}
	}
	for _, want := range []string{
		"--brand-bg: #F8FAFC", "--brand-surface: #FFFFFF", "--brand-border: #E2E8F0",
		"--brand-ink: #0F172A", "--brand-muted: #475569", "--brand-primary: #0F766E",
		"--brand-accent: #B45309", "--brand-success: #15803D", "--brand-warning: #B45309",
		"--brand-danger: #B91C1C", "@media (prefers-color-scheme: dark)",
		"--brand-bg: #0B1220", "--brand-primary: #2DD4BF",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("app.css missing %q", want)
		}
	}
	if strings.Contains(css, "http://") || strings.Contains(css, "https://") {
		t.Fatal("app.css references external resources")
	}
	if strings.Contains(js, "http://") || strings.Contains(js, "https://") {
		t.Fatal("app.js references external resources")
	}
	for _, want := range []string{"#token=", "/api/session"} {
		if !strings.Contains(js, want) {
			t.Fatalf("app.js missing %q", want)
		}
	}

	resp = doRequest(t, http.DefaultClient, http.MethodGet, base+"/assets/missing.js", "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing asset status = %d, want 404", resp.StatusCode)
	}
	resp.Body.Close()

	resp = doRequest(t, http.DefaultClient, http.MethodGet, base+"/api/session", "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/session status = %d, want 401", resp.StatusCode)
	}
	assertSecurityHeaders(t, resp, true)
	resp.Body.Close()
}

func validYAML(local string) string {
	return "name: testjob\nsftp:\n  host: example.com\n  user: alice\n  remote_path: /photos\nlocal_path: " + local + "\nsync:\n  interval: 60s\n"
}

func TestProxyAllowlistedRoutesAndErrorPassThrough(t *testing.T) {
	local := filepath.Join(t.TempDir(), "dest")
	fake := &fakeDaemon{}
	fake.serve = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/jobs":
			_ = json.NewEncoder(w).Encode([]daemon.JobResponse{{ID: "abc12345", Name: "test"}})
		case r.Method == http.MethodPost && r.URL.Path == "/jobs":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(daemon.JobResponse{ID: "abc12345"})
		case r.Method == http.MethodGet && r.URL.Path == "/jobs/abc12345":
			_ = json.NewEncoder(w).Encode(daemon.JobResponse{ID: "abc12345", Name: "test"})
		case r.Method == http.MethodDelete && r.URL.Path == "/jobs/abc12345":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && (r.URL.Path == "/jobs/abc12345/sync" ||
			r.URL.Path == "/jobs/abc12345/pause" ||
			r.URL.Path == "/jobs/abc12345/resume"):
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(daemon.JobResponse{ID: "abc12345"})
		case r.Method == http.MethodPost && r.URL.Path == "/jobs/abc12345/reload":
			_ = json.NewEncoder(w).Encode(daemon.JobResponse{ID: "abc12345"})
		case r.Method == http.MethodPut && r.URL.Path == "/jobs/abc12345/config":
			_ = json.NewEncoder(w).Encode(daemon.JobResponse{ID: "abc12345"})
		case r.Method == http.MethodGet && r.URL.Path == "/jobs/abc12345/history":
			_ = json.NewEncoder(w).Encode(state.HistoryPage{Items: []state.HistoryEntry{{Path: "/photos/a.jpg", Outcome: state.OutcomeImported}}})
		case r.Method == http.MethodGet && r.URL.Path == "/jobs/missing":
			http.Error(w, "job missing not found", http.StatusNotFound)
		default:
			http.NotFound(w, r)
		}
	}
	opts := Options{}
	srv, base := newWebTest(t, fake, opts)
	client, csrf, _ := createSession(t, srv, base)

	resp := doRequest(t, client, http.MethodGet, base+"/api/jobs", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/jobs status = %d, want 200", resp.StatusCode)
	}
	if got := readAll(t, resp); !strings.Contains(got, "abc12345") {
		t.Fatalf("GET /api/jobs body = %q", got)
	}

	// POST /api/jobs requires a config file inside the config directory.
	configDir := srv.proxy.configDir
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(configDir, "testjob.yaml")
	if err := os.WriteFile(cfgPath, []byte(validYAML(local)), 0o600); err != nil {
		t.Fatal(err)
	}
	resp = writeSigned(t, client, srv, csrf, http.MethodPost, base+"/api/jobs", `{"config_path":"`+cfgPath+`"}`, nil)
	if resp.StatusCode != http.StatusCreated {
		body := readAll(t, resp)
		t.Fatalf("POST /api/jobs status = %d, body = %s", resp.StatusCode, body)
	}
	resp.Body.Close()

	resp = doRequest(t, client, http.MethodGet, base+"/api/jobs/abc12345", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET job status = %d, want 200", resp.StatusCode)
	}
	resp.Body.Close()

	resp = writeSigned(t, client, srv, csrf, http.MethodDelete, base+"/api/jobs/abc12345", "", nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE job status = %d, want 204", resp.StatusCode)
	}
	resp.Body.Close()

	for _, action := range []string{"sync", "pause", "resume"} {
		resp = writeSigned(t, client, srv, csrf, http.MethodPost, base+"/api/jobs/abc12345/"+action, "", nil)
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("POST %s status = %d, want 202", action, resp.StatusCode)
		}
		resp.Body.Close()
	}

	resp = writeSigned(t, client, srv, csrf, http.MethodPost, base+"/api/jobs/abc12345/reload", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST reload status = %d, want 200", resp.StatusCode)
	}
	resp.Body.Close()

	// PUT config validates locally and forwards raw YAML.
	yamlBody := validYAML(local)
	resp = writeSigned(t, client, srv, csrf, http.MethodPut, base+"/api/jobs/abc12345/config", yamlBody, map[string]string{"Content-Type": "application/x-yaml"})
	if resp.StatusCode != http.StatusOK {
		body := readAll(t, resp)
		t.Fatalf("PUT config status = %d, body = %s", resp.StatusCode, body)
	}
	resp.Body.Close()

	// History forwards only outcome/limit/cursor query parameters.
	resp = doRequest(t, client, http.MethodGet, base+"/api/jobs/abc12345/history?outcome=failed&limit=10&cursor=abc&evil=1", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET history status = %d, want 200", resp.StatusCode)
	}
	if got := readAll(t, resp); !strings.Contains(got, "imported") {
		t.Fatalf("history body = %q", got)
	}

	// Unknown job error text/status passes through.
	resp = doRequest(t, client, http.MethodGet, base+"/api/jobs/missing", "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET missing job status = %d, want 404", resp.StatusCode)
	}
	if got := readAll(t, resp); !strings.Contains(got, "job missing not found") {
		t.Fatalf("missing job body = %q", got)
	}

	reqs := fake.requests()
	var sawAdd, sawPut, sawHistory bool
	for _, req := range reqs {
		switch {
		case req.Method == http.MethodPost && req.Path == "/jobs":
			sawAdd = true
			if !strings.Contains(req.Body, `"config_path":"`+cfgPath+`"`) {
				t.Fatalf("proxied POST /jobs body = %q, want config_path %q", req.Body, cfgPath)
			}
		case req.Method == http.MethodPut && req.Path == "/jobs/abc12345/config":
			sawPut = true
			if req.ContentType != "application/x-yaml" || req.Body != yamlBody {
				t.Fatalf("proxied PUT config content-type=%q body=%q", req.ContentType, req.Body)
			}
		case req.Method == http.MethodGet && req.Path == "/jobs/abc12345/history":
			sawHistory = true
			q, err := url.ParseQuery(req.RawQuery)
			if err != nil {
				t.Fatal(err)
			}
			if q.Get("outcome") != "failed" || q.Get("limit") != "10" || q.Get("cursor") != "abc" || q.Get("evil") != "" {
				t.Fatalf("history query = %q, want only outcome/limit/cursor", req.RawQuery)
			}
		}
	}
	if !sawAdd || !sawPut || !sawHistory {
		t.Fatalf("missing expected proxied requests: add=%v put=%v history=%v (%+v)", sawAdd, sawPut, sawHistory, reqs)
	}
}

func TestAddJobConfigPathConfinement(t *testing.T) {
	fake := &fakeDaemon{serve: func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}}
	srv, base := newWebTest(t, fake, Options{})
	client, csrf, _ := createSession(t, srv, base)

	cfgDir := srv.proxy.configDir
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "outside.yaml")
	if err := os.WriteFile(outside, []byte(validYAML(filepath.Join(outsideDir, "dest"))), 0o600); err != nil {
		t.Fatal(err)
	}
	// Symlink inside the config dir pointing outside must also be rejected.
	link := filepath.Join(cfgDir, "link.yaml")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		path   string
		status int
	}{
		{"absolute outside", outside, http.StatusForbidden},
		{"symlink escape", link, http.StatusForbidden},
		{"relative", "relative.yaml", http.StatusBadRequest},
		{"missing inside", filepath.Join(cfgDir, "missing.yaml"), http.StatusBadRequest},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			resp := writeSigned(t, client, srv, csrf, http.MethodPost, base+"/api/jobs", `{"config_path":"`+tt.path+`"}`, nil)
			defer resp.Body.Close()
			if resp.StatusCode != tt.status {
				body, _ := io.ReadAll(resp.Body)
				t.Fatalf("status = %d, want %d (body %s)", resp.StatusCode, tt.status, body)
			}
		})
	}
	if reqs := fake.requests(); len(reqs) != 0 {
		t.Fatalf("invalid config paths reached daemon: %+v", reqs)
	}
}

func TestUpdateConfigRejectsPlaintextPasswordAndOversize(t *testing.T) {
	fake := &fakeDaemon{serve: func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}}
	srv, base := newWebTest(t, fake, Options{})
	client, csrf, _ := createSession(t, srv, base)

	secret := "topsecretpassword"
	withPassword := "name: x\nsftp:\n  host: example.com\n  user: alice\n  password: " + secret + "\n  remote_path: /photos\nlocal_path: /tmp/dest\nsync:\n  interval: 60s\n"
	resp := writeSigned(t, client, srv, csrf, http.MethodPut, base+"/api/jobs/abc12345/config", withPassword, map[string]string{"Content-Type": "application/x-yaml"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("plaintext password PUT status = %d, want 400", resp.StatusCode)
	}
	body := readAll(t, resp)
	if !strings.Contains(body, "password") || strings.Contains(body, secret) {
		t.Fatalf("plaintext password error body = %q", body)
	}

	resp = writeSigned(t, client, srv, csrf, http.MethodPut, base+"/api/jobs/abc12345/config", "name: broken\n", map[string]string{"Content-Type": "application/x-yaml"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid config PUT status = %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()

	oversize := strings.Repeat("a", maxConfigBody+1)
	resp = writeSigned(t, client, srv, csrf, http.MethodPut, base+"/api/jobs/abc12345/config", oversize, map[string]string{"Content-Type": "application/x-yaml"})
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize config PUT status = %d, want 413", resp.StatusCode)
	}
	resp.Body.Close()

	if reqs := fake.requests(); len(reqs) != 0 {
		t.Fatalf("invalid config PUT reached daemon: %+v", reqs)
	}
}

func TestGetJobConfigRedactsSecrets(t *testing.T) {
	baseDir := t.TempDir()
	local := filepath.Join(baseDir, "dest")
	secret := "do-not-leak-this-password"
	cfgPath := filepath.Join(baseDir, "legacy.yaml")
	rawYAML := "name: Legacy\nsftp:\n  host: photos.example.com\n  port: 2222\n  user: alice\n  password: " + secret + "\n  remote_path: /photos\nlocal_path: " + local + "\nsync:\n  interval: 60s\n  workers: 2\n  folder_structure: year_month\n  collision_policy: rename\n  max_attempts: 3\n  verify: size\n  max_bytes_per_sec: 1024\n"
	if err := os.WriteFile(cfgPath, []byte(rawYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	fake := &fakeDaemon{serve: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/jobs/abc12345":
			_ = json.NewEncoder(w).Encode(daemon.JobResponse{ID: "abc12345", ConfigPath: cfgPath, LocalPath: local})
		case "/jobs/missing":
			http.Error(w, "job missing not found", http.StatusNotFound)
		default:
			http.NotFound(w, r)
		}
	}}
	srv, base := newWebTest(t, fake, Options{})
	client, _, _ := createSession(t, srv, base)

	resp := doRequest(t, client, http.MethodGet, base+"/api/jobs/abc12345/config", "", nil)
	if resp.StatusCode != http.StatusOK {
		body := readAll(t, resp)
		t.Fatalf("GET config status = %d, body = %s", resp.StatusCode, body)
	}
	body := readAll(t, resp)
	if strings.Contains(body, secret) {
		t.Fatalf("GET config leaked plaintext password: %s", body)
	}
	if strings.Contains(body, `"password":`) {
		t.Fatalf("GET config included a password field: %s", body)
	}
	var view configView
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatalf("decode config view: %v (%s)", err, body)
	}
	if !view.HasPlaintextPassword {
		t.Fatal("has_plaintext_password = false, want true")
	}
	if len(view.Warnings) == 0 || !strings.Contains(strings.Join(view.Warnings, " "), "plaintext") {
		t.Fatalf("warnings = %v, want plaintext warning", view.Warnings)
	}
	if view.SFTP.Host != "photos.example.com" || view.SFTP.Port != 2222 || view.SFTP.User != "alice" || view.SFTP.RemotePath != "/photos" {
		t.Fatalf("sftp view = %+v", view.SFTP)
	}
	if view.SFTP.AuthMethod == "" {
		t.Fatal("auth_method is empty")
	}
	if view.LocalPath != local || view.Sync.Interval != "1m0s" || view.Sync.Workers != 2 || view.Sync.FolderStructure != "year_month" || view.Sync.CollisionPolicy != "rename" || view.Sync.MaxAttempts != 3 || view.Sync.Verify != "size" || view.Sync.MaxBytesPerSec != 1024 {
		t.Fatalf("config view = %+v sync=%+v", view, view.Sync)
	}

	resp = doRequest(t, client, http.MethodGet, base+"/api/jobs/missing/config", "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET missing job config status = %d, want 404", resp.StatusCode)
	}
	if got := readAll(t, resp); !strings.Contains(got, "job missing not found") {
		t.Fatalf("missing job config body = %q", got)
	}
}

func TestGetJobConfigReferenceAuthDoesNotReadSecret(t *testing.T) {
	baseDir := t.TempDir()
	local := filepath.Join(baseDir, "dest")
	cfgPath := filepath.Join(baseDir, "modern.yaml")
	rawYAML := "name: Modern\nsftp:\n  host: photos.example.com\n  user: alice\n  password_file: /home/alice/.sftp-password\n  key_path: /home/alice/.ssh/id_ed25519\n  passphrase_keychain: sftpsync/work\n  remote_path: /photos\nlocal_path: " + local + "\nsync:\n  interval: 60s\n"
	if err := os.WriteFile(cfgPath, []byte(rawYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := &fakeDaemon{serve: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(daemon.JobResponse{ID: "abc12345", ConfigPath: cfgPath, LocalPath: local})
	}}
	srv, base := newWebTest(t, fake, Options{})
	client, _, _ := createSession(t, srv, base)
	resp := doRequest(t, client, http.MethodGet, base+"/api/jobs/abc12345/config", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	var view configView
	if err := json.NewDecoder(resp.Body).Decode(&view); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if view.HasPlaintextPassword {
		t.Fatal("has_plaintext_password = true, want false")
	}
	if view.SFTP.PasswordFile != "/home/alice/.sftp-password" || view.SFTP.KeyPath != "/home/alice/.ssh/id_ed25519" || view.SFTP.PassphraseKeychain != "sftpsync/work" {
		t.Fatalf("references = %+v", view.SFTP)
	}
}

func TestCreateConfigWritesConfinedFile(t *testing.T) {
	srv, base := newWebTest(t, &fakeDaemon{}, Options{ConfigDir: filepath.Join(t.TempDir(), "jobs")})
	client, csrf, _ := createSession(t, srv, base)
	payload := `{
		"name": "Sony A7IV",
		"sftp": {"host":"photos.example.com","port":22,"user":"me","remote_path":"/photos","password_file":"/home/me/.secret"},
		"local_path": "/tmp/dest",
		"sync": {"interval":"60s","workers":2,"extensions":[".jpg"],"folder_structure":"year_month","collision_policy":"rename","max_attempts":3,"verify":"size","group_sidecars":true,"max_bytes_per_sec":0}
	}`
	resp := writeSigned(t, client, srv, csrf, http.MethodPost, base+"/api/configs", payload, nil)
	if resp.StatusCode != http.StatusCreated {
		body := readAll(t, resp)
		t.Fatalf("POST /api/configs status = %d, body = %s", resp.StatusCode, body)
	}
	var out struct {
		ConfigPath string `json:"config_path"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	wantPath := filepath.Join(srv.proxy.configDir, "sony-a7iv.yaml")
	if out.ConfigPath != wantPath {
		t.Fatalf("config_path = %q, want %q", out.ConfigPath, wantPath)
	}
	if !filepath.IsAbs(out.ConfigPath) {
		t.Fatalf("config_path = %q, want absolute", out.ConfigPath)
	}
	dirInfo, err := os.Stat(filepath.Dir(out.ConfigPath))
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("config dir mode = %04o, want 0700", dirInfo.Mode().Perm())
	}
	fileInfo, err := os.Stat(out.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if fileInfo.Mode().Perm() != 0o600 {
		t.Fatalf("config file mode = %04o, want 0600", fileInfo.Mode().Perm())
	}
	cfg, err := config.Load(out.ConfigPath)
	if err != nil {
		t.Fatalf("saved config does not load: %v", err)
	}
	if cfg.Name != "Sony A7IV" || cfg.SFTP.Host != "photos.example.com" || cfg.SFTP.PasswordFile != "/home/me/.secret" || cfg.Sync.Workers != 2 || cfg.Sync.FolderStructure != "year_month" {
		t.Fatalf("loaded config = %+v", cfg)
	}
	if cfg.SFTP.Password != "" {
		t.Fatalf("saved config has a password: %q", cfg.SFTP.Password)
	}

	// Collision without overwrite -> 409.
	resp = writeSigned(t, client, srv, csrf, http.MethodPost, base+"/api/configs", payload, nil)
	if resp.StatusCode != http.StatusConflict {
		body := readAll(t, resp)
		t.Fatalf("collision status = %d, want 409 (body %s)", resp.StatusCode, body)
	}
	resp.Body.Close()

	// Overwrite succeeds.
	overwritePayload := strings.Replace(payload, `"local_path": "/tmp/dest"`, `"local_path": "/tmp/other", "overwrite": true`, 1)
	resp = writeSigned(t, client, srv, csrf, http.MethodPost, base+"/api/configs", overwritePayload, nil)
	if resp.StatusCode != http.StatusCreated {
		body := readAll(t, resp)
		t.Fatalf("overwrite status = %d, want 201 (body %s)", resp.StatusCode, body)
	}
	resp.Body.Close()
	cfg, err = config.Load(wantPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LocalPath != "/tmp/other" {
		t.Fatalf("overwritten local_path = %q, want /tmp/other", cfg.LocalPath)
	}
}

func TestCreateConfigRejectsPlaintextPasswordAndInvalid(t *testing.T) {
	srv, base := newWebTest(t, &fakeDaemon{}, Options{ConfigDir: filepath.Join(t.TempDir(), "jobs")})
	client, csrf, _ := createSession(t, srv, base)

	bad := []struct {
		name string
		body string
	}{
		{
			name: "plaintext password",
			body: `{"name":"Bad","sftp":{"host":"example.com","user":"me","password":"supersecret","remote_path":"/photos"},"local_path":"/tmp/dest","sync":{"interval":"60s"}}`,
		},
		{
			name: "invalid config",
			body: `{"name":"Bad","sftp":{"host":"","user":"me","remote_path":"/photos"},"local_path":"/tmp/dest","sync":{"interval":"60s"}}`,
		},
		{
			name: "bad port",
			body: `{"name":"Bad","sftp":{"host":"example.com","port":70000,"user":"me","remote_path":"/photos"},"local_path":"/tmp/dest","sync":{"interval":"60s"}}`,
		},
	}
	for _, tt := range bad {
		t.Run(tt.name, func(t *testing.T) {
			resp := writeSigned(t, client, srv, csrf, http.MethodPost, base+"/api/configs", tt.body, nil)
			body := readAll(t, resp)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %s)", resp.StatusCode, body)
			}
			if tt.name == "plaintext password" && strings.Contains(body, "supersecret") {
				t.Fatalf("error leaked secret: %s", body)
			}
			entries, err := os.ReadDir(srv.proxy.configDir)
			if err == nil && len(entries) != 0 {
				t.Fatalf("invalid payload wrote files: %v", entries)
			}
		})
	}
}

func TestTestConfigDryRunTempConfigAndErrors(t *testing.T) {
	tmpRoot := t.TempDir()
	srv, base := newWebTest(t, &fakeDaemon{}, Options{
		DryRun: func(ctx context.Context, cfg *config.Config) syncer.DryRunResult {
			return syncer.DryRunResult{
				Connected:           true,
				RemoteFiles:         5,
				EligibleFiles:       4,
				EligibleBytes:       2048,
				Sample:              []syncer.DryRunFile{{Path: "/photos/a.jpg", Size: 1024}},
				DestinationPath:     cfg.LocalPath,
				DestinationWritable: true,
				FreeBytes:           1 << 30,
				FreeSpaceKnown:      true,
				FreeSpaceSufficient: true,
				Warnings:            []string{"sample warning"},
			}
		},
	})
	t.Setenv("TMPDIR", tmpRoot)
	client, csrf, _ := createSession(t, srv, base)
	payload := `{"name":"Dry","sftp":{"host":"example.com","user":"me","remote_path":"/photos","password_file":"/home/me/.secret"},"local_path":"/tmp/dest","sync":{"interval":"60s","workers":2}}`
	resp := writeSigned(t, client, srv, csrf, http.MethodPost, base+"/api/test", payload, nil)
	if resp.StatusCode != http.StatusOK {
		body := readAll(t, resp)
		t.Fatalf("POST /api/test status = %d, body = %s", resp.StatusCode, body)
	}
	body := readAll(t, resp)
	var out testOutput
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode test output: %v (%s)", err, body)
	}
	if !out.OK || !out.Valid || !out.Connected || out.Name != "Dry" || out.RemoteFiles != 5 || out.EligibleFiles != 4 || out.EligibleBytes != 2048 || len(out.Sample) != 1 || len(out.Warnings) != 1 {
		t.Fatalf("test output = %+v", out)
	}
	if out.ConfigPath != "" {
		t.Fatalf("config_path = %q, want empty temp path", out.ConfigPath)
	}
	entries, err := os.ReadDir(tmpRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temp config was not deleted: %v", entries)
	}

	// Plaintext password is rejected before dry-run.
	bad := `{"sftp":{"host":"example.com","user":"me","password":"secret","remote_path":"/photos"},"local_path":"/tmp/dest"}`
	resp = writeSigned(t, client, srv, csrf, http.MethodPost, base+"/api/test", bad, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("plaintext password test status = %d, want 400", resp.StatusCode)
	}
	if got := readAll(t, resp); !strings.Contains(got, `"ok":false`) || strings.Contains(got, "secret") {
		t.Fatalf("plaintext test body = %q", got)
	}

	// Dry-run failures are returned in-band with valid:true and ok:false.
	srv2, base2 := newWebTest(t, &fakeDaemon{}, Options{
		DryRun: func(context.Context, *config.Config) syncer.DryRunResult {
			return syncer.DryRunResult{Error: "connect: refused", Warnings: []string{}}
		},
	})
	client2, csrf2, _ := createSession(t, srv2, base2)
	resp = writeSigned(t, client2, srv2, csrf2, http.MethodPost, base2+"/api/test", payload, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dry-run failure status = %d, want 200", resp.StatusCode)
	}
	var out2 testOutput
	if err := json.NewDecoder(resp.Body).Decode(&out2); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if out2.OK || !out2.Valid || out2.Error != "connect: refused" {
		t.Fatalf("dry-run failure output = %+v", out2)
	}
}

func TestOpenDestinationUsesArgvAndDaemonPath(t *testing.T) {
	local := filepath.Join(t.TempDir(), "dest")
	fake := &fakeDaemon{serve: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/jobs/abc12345":
			_ = json.NewEncoder(w).Encode(daemon.JobResponse{ID: "abc12345", LocalPath: local})
		case "/jobs/relative":
			_ = json.NewEncoder(w).Encode(daemon.JobResponse{ID: "relative", LocalPath: "relative/dir"})
		case "/jobs/empty":
			_ = json.NewEncoder(w).Encode(daemon.JobResponse{ID: "empty"})
		default:
			http.Error(w, "job not found", http.StatusNotFound)
		}
	}}
	var mu sync.Mutex
	var commands []struct {
		name string
		args []string
	}
	runner := func(ctx context.Context, name string, args ...string) error {
		mu.Lock()
		commands = append(commands, struct {
			name string
			args []string
		}{name: name, args: append([]string{}, args...)})
		mu.Unlock()
		return nil
	}
	srv, base := newWebTest(t, fake, Options{GOOS: "linux", RunCommand: runner})
	client, csrf, _ := createSession(t, srv, base)

	// The request body is ignored: only the job's local_path is opened.
	resp := writeSigned(t, client, srv, csrf, http.MethodPost, base+"/api/jobs/abc12345/open-destination", `{"path":"/evil/path"}`, nil)
	if resp.StatusCode != http.StatusOK {
		body := readAll(t, resp)
		t.Fatalf("open-destination status = %d, body = %s", resp.StatusCode, body)
	}
	if got := readAll(t, resp); !strings.Contains(got, `"opened":true`) {
		t.Fatalf("open-destination body = %q", got)
	}
	mu.Lock()
	if len(commands) != 1 || commands[0].name != "xdg-open" || len(commands[0].args) != 1 || commands[0].args[0] != local {
		t.Fatalf("commands = %+v, want xdg-open [%s]", commands, local)
	}
	mu.Unlock()

	// Relative paths are rejected without running the opener.
	resp = writeSigned(t, client, srv, csrf, http.MethodPost, base+"/api/jobs/relative/open-destination", "", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("relative path status = %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()
	resp = writeSigned(t, client, srv, csrf, http.MethodPost, base+"/api/jobs/empty/open-destination", "", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty path status = %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()
	resp = writeSigned(t, client, srv, csrf, http.MethodPost, base+"/api/jobs/missing/open-destination", "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing job status = %d, want 404", resp.StatusCode)
	}
	resp.Body.Close()
	mu.Lock()
	if len(commands) != 1 {
		t.Fatalf("opener ran for rejected paths: %+v", commands)
	}
	mu.Unlock()

	srv2, base2 := newWebTest(t, fake, Options{GOOS: "darwin", RunCommand: runner})
	client2, csrf2, _ := createSession(t, srv2, base2)
	resp = writeSigned(t, client2, srv2, csrf2, http.MethodPost, base2+"/api/jobs/abc12345/open-destination", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("darwin open status = %d", resp.StatusCode)
	}
	resp.Body.Close()
	mu.Lock()
	if len(commands) != 2 || commands[1].name != "open" || commands[1].args[0] != local {
		t.Fatalf("darwin commands = %+v, want open [%s]", commands, local)
	}
	mu.Unlock()
}

func TestLogsFiltersCapAndMissingFile(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "sftpsyncd.log")
	lines := []string{
		`{"time":"2024-01-01T00:00:00Z","level":"INFO","msg":"hello","job_id":"abc12345"}`,
		`{"time":"2024-01-01T00:00:01Z","level":"ERROR","msg":"boom","job_id":"def67890"}`,
		`time=2024-01-01 level=WARN msg="plain warn" job_id=abc12345`,
		`2024-01-01 [ERROR] job abc12345 failed`,
		`2024-01-01 INFO level=DEBUG job_id=def67890 detail`,
		`plain line without a level`,
	}
	if err := os.WriteFile(logPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv, base := newWebTest(t, &fakeDaemon{}, Options{LogPath: logPath})
	client, _, _ := createSession(t, srv, base)

	getLogs := func(query string) logsResponse {
		t.Helper()
		resp := doRequest(t, client, http.MethodGet, base+"/api/logs"+query, "", nil)
		if resp.StatusCode != http.StatusOK {
			body := readAll(t, resp)
			t.Fatalf("GET /api/logs%s status = %d, body = %s", query, resp.StatusCode, body)
		}
		var out logsResponse
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return out
	}

	all := getLogs("")
	if all.Path != logPath || len(all.Lines) != len(lines) {
		t.Fatalf("default logs = %+v, want %d lines", all, len(lines))
	}
	lastTwo := getLogs("?lines=2")
	if len(lastTwo.Lines) != 2 || lastTwo.Lines[0] != lines[4] || lastTwo.Lines[1] != lines[5] {
		t.Fatalf("lines=2 = %+v", lastTwo.Lines)
	}
	jobLogs := getLogs("?job=abc12345")
	if len(jobLogs.Lines) != 3 {
		t.Fatalf("job=abc12345 lines = %+v, want 3", jobLogs.Lines)
	}
	for _, line := range jobLogs.Lines {
		if !strings.Contains(line, "abc12345") {
			t.Fatalf("job filter returned unrelated line: %q", line)
		}
	}
	errorLogs := getLogs("?level=error")
	if len(errorLogs.Lines) != 2 {
		t.Fatalf("level=error lines = %+v, want 2", errorLogs.Lines)
	}
	both := getLogs("?job=abc12345&level=error")
	if len(both.Lines) != 1 || !strings.Contains(both.Lines[0], "[ERROR] job abc12345") {
		t.Fatalf("job+level lines = %+v", both.Lines)
	}

	// A path query parameter is ignored; only the configured log file is read.
	resp := doRequest(t, client, http.MethodGet, base+"/api/logs?path=/etc/passwd", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("path query status = %d", resp.StatusCode)
	}
	var ignored logsResponse
	if err := json.NewDecoder(resp.Body).Decode(&ignored); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if ignored.Path != logPath || len(ignored.Lines) != len(lines) {
		t.Fatalf("path override changed logs response: %+v", ignored)
	}

	// lines is capped at maxLogLines.
	bigPath := filepath.Join(t.TempDir(), "big.log")
	var b strings.Builder
	for i := 0; i < maxLogLines+5; i++ {
		b.WriteString("line\n")
	}
	if err := os.WriteFile(bigPath, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	srvBig, baseBig := newWebTest(t, &fakeDaemon{}, Options{LogPath: bigPath})
	clientBig, _, _ := createSession(t, srvBig, baseBig)
	resp = doRequest(t, clientBig, http.MethodGet, baseBig+"/api/logs?lines=999999", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("big log status = %d", resp.StatusCode)
	}
	var capped logsResponse
	if err := json.NewDecoder(resp.Body).Decode(&capped); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(capped.Lines) != maxLogLines {
		t.Fatalf("capped lines = %d, want %d", len(capped.Lines), maxLogLines)
	}

	// Missing log file is a warning empty state, not a crash.
	missingPath := filepath.Join(t.TempDir(), "missing.log")
	srvMissing, baseMissing := newWebTest(t, &fakeDaemon{}, Options{LogPath: missingPath})
	clientMissing, _, _ := createSession(t, srvMissing, baseMissing)
	resp = doRequest(t, clientMissing, http.MethodGet, baseMissing+"/api/logs", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("missing log status = %d, want 200", resp.StatusCode)
	}
	var missing logsResponse
	if err := json.NewDecoder(resp.Body).Decode(&missing); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !missing.Missing || len(missing.Lines) != 0 {
		t.Fatalf("missing log response = %+v", missing)
	}
}

type sseRecorder struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	header http.Header
	status int
	wrote  chan struct{}
}

func newSSERecorder() *sseRecorder {
	return &sseRecorder{header: make(http.Header), wrote: make(chan struct{}, 1)}
}

func (r *sseRecorder) Header() http.Header { return r.header }
func (r *sseRecorder) WriteHeader(status int) {
	r.mu.Lock()
	r.status = status
	r.mu.Unlock()
}
func (r *sseRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	n, err := r.buf.Write(p)
	r.mu.Unlock()
	select {
	case r.wrote <- struct{}{}:
	default:
	}
	return n, err
}
func (r *sseRecorder) Flush() {}
func (r *sseRecorder) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.String()
}

func TestEventsSSEInitialSnapshotAndCancel(t *testing.T) {
	fake := &fakeDaemon{serve: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]daemon.JobResponse{{ID: "abc12345", Status: daemon.StatusResponse{Phase: "idle"}}})
	}}
	srv, base := newWebTest(t, fake, Options{ActiveInterval: 10 * time.Millisecond, IdleInterval: 20 * time.Millisecond})
	_, csrf, cookie := createSession(t, srv, base)
	_ = csrf

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/events?topic=jobs", nil).WithContext(ctx)
	req.Host = srv.host
	req.AddCookie(cookie)
	rec := newSSERecorder()
	done := make(chan struct{})
	go func() {
		srv.ServeHTTP(rec, req)
		close(done)
	}()

	select {
	case <-rec.wrote:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial SSE snapshot")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE handler did not exit after request context cancelled")
	}
	out := rec.String()
	if !strings.Contains(out, "event: jobs") || !strings.Contains(out, "abc12345") {
		t.Fatalf("SSE output missing initial snapshot:\n%s", out)
	}
	if rec.header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("SSE Content-Type = %q", rec.header.Get("Content-Type"))
	}
	if rec.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("SSE Cache-Control = %q, want no-store", rec.header.Get("Cache-Control"))
	}

	// Unsupported topics are rejected.
	resp := doRequest(t, http.DefaultClient, http.MethodGet, base+"/api/events?topic=unknown", "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated events status = %d, want 401", resp.StatusCode)
	}
	resp.Body.Close()
	client, _, _ := createSessionHelperReuse(t, srv, cookie)
	resp = doRequest(t, client, http.MethodGet, base+"/api/events?topic=unknown", "", nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown topic status = %d, want 400", resp.StatusCode)
	}
	resp.Body.Close()
}

func createSessionHelperReuse(t *testing.T, srv *Server, cookie *http.Cookie) (*http.Client, string, *http.Cookie) {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	base, err := url.Parse(srv.origin)
	if err != nil {
		t.Fatal(err)
	}
	jar.SetCookies(base, []*http.Cookie{cookie})
	client := &http.Client{Jar: jar}
	resp := doRequest(t, client, http.MethodGet, srv.origin+"/api/session", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/session with existing cookie status = %d", resp.StatusCode)
	}
	var out struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return client, out.CSRFToken, cookie
}

func TestAdaptiveCadenceDefaults(t *testing.T) {
	srv, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if srv.proxy.activeInterval != time.Second {
		t.Fatalf("activeInterval = %v, want 1s", srv.proxy.activeInterval)
	}
	if srv.proxy.idleInterval != 30*time.Second {
		t.Fatalf("idleInterval = %v, want 30s", srv.proxy.idleInterval)
	}
	active := []daemon.JobResponse{
		{Status: daemon.StatusResponse{Phase: "scanning"}},
		{Status: daemon.StatusResponse{Phase: "downloading"}},
	}
	for _, job := range active {
		if !jobsActive([]daemon.JobResponse{job}) {
			t.Fatalf("jobsActive(%q) = false, want true", job.Status.Phase)
		}
	}
	for _, phase := range []string{"idle", "paused", "error"} {
		if jobsActive([]daemon.JobResponse{{Status: daemon.StatusResponse{Phase: phase}}}) {
			t.Fatalf("jobsActive(%q) = true, want false", phase)
		}
	}
}

func TestDoctorEndpointUsesSharedChecks(t *testing.T) {
	env := doctor.Env{
		Version:        "",
		SocketPath:     filepath.Join(t.TempDir(), "missing.sock"),
		RegistryPath:   filepath.Join(t.TempDir(), "missing-registry.json"),
		LogPath:        filepath.Join(t.TempDir(), "missing.log"),
		KnownHostsPath: filepath.Join(t.TempDir(), "missing-known-hosts"),
		SSHAuthSock:    "",
		Client:         &staticLister{err: io.EOF},
		FreeBytes:      func(string) (uint64, bool) { return 0, false },
	}
	srv, base := newWebTest(t, &fakeDaemon{}, Options{
		Version:   "v9.9.9",
		DoctorEnv: func() doctor.Env { return env },
	})
	client, _, _ := createSession(t, srv, base)
	resp := doRequest(t, client, http.MethodGet, base+"/api/doctor", "", nil)
	if resp.StatusCode != http.StatusOK {
		body := readAll(t, resp)
		t.Fatalf("GET /api/doctor status = %d, body = %s", resp.StatusCode, body)
	}
	assertSecurityHeaders(t, resp, true)
	var report doctor.Report
	if err := json.NewDecoder(resp.Body).Decode(&report); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if report.OK {
		t.Fatal("report.OK = true, want false for failing env")
	}
	if report.Version != "v9.9.9" {
		t.Fatalf("report.Version = %q, want server version fallback v9.9.9", report.Version)
	}
	if len(report.Checks) != 9 {
		t.Fatalf("len(checks) = %d, want 9", len(report.Checks))
	}
	names := map[string]bool{}
	for _, check := range report.Checks {
		names[check.Name] = true
	}
	for _, name := range []string{"version", "daemon", "socket", "registry", "job_configs", "ssh_agent", "known_hosts", "log_file", "disk_space"} {
		if !names[name] {
			t.Fatalf("doctor report missing check %q", name)
		}
	}
}

type staticLister struct {
	jobs []daemon.JobResponse
	err  error
}

func (l *staticLister) ListJobs() ([]daemon.JobResponse, error) {
	return l.jobs, l.err
}

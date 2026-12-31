package webui

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/r1chjames/sftp-sync/internal/config"
	"github.com/r1chjames/sftp-sync/internal/doctor"
	"github.com/r1chjames/sftp-sync/internal/logfile"
	"github.com/r1chjames/sftp-sync/internal/syncer"
)

const (
	sessionCookieName = "sftpsync_session"

	// contentSecurityPolicy matches docs/web-ui-design.md §1.1.
	contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'"
)

// Options configures the loopback Web UI server. Zero values select the
// production defaults; tests inject the daemon client, config dir and hooks.
type Options struct {
	Port    int
	Version string

	ConfigDir     string
	LogPath       string
	DaemonBaseURL string
	DaemonClient  *http.Client

	DoctorEnv  func() doctor.Env
	DryRun     func(context.Context, *config.Config) syncer.DryRunResult
	RunCommand func(context.Context, string, ...string) error
	GOOS       string

	ActiveInterval time.Duration
	IdleInterval   time.Duration
}

type session struct {
	csrf string
}

type sessionContextKey struct{}

// Server serves the embedded Web UI and the loopback /api/* surface.
type Server struct {
	opts      Options
	version   string
	bootstrap string
	assets    fs.FS

	mu       sync.Mutex
	sessions map[string]*session

	port   int
	host   string
	origin string

	proxy *proxy
	mux   *http.ServeMux
}

// New creates a server. The loopback address and port are fixed by Listen.
func New(opts Options) (*Server, error) {
	if opts.Version == "" {
		opts.Version = "dev"
	}
	if opts.ConfigDir == "" {
		opts.ConfigDir = config.ExpandHome("~/.config/sftpsync/jobs")
	}
	if opts.LogPath == "" {
		opts.LogPath = logfile.DefaultPath()
	}
	if opts.DaemonBaseURL == "" {
		opts.DaemonBaseURL = "http://daemon"
	}
	if opts.DaemonClient == nil {
		opts.DaemonClient = unixSocketClient()
	}
	if opts.GOOS == "" {
		opts.GOOS = defaultGOOS
	}
	if opts.ActiveInterval <= 0 {
		opts.ActiveInterval = defaultActiveInterval
	}
	if opts.IdleInterval <= 0 {
		opts.IdleInterval = defaultIdleInterval
	}

	token, err := randomToken()
	if err != nil {
		return nil, fmt.Errorf("generate bootstrap token: %w", err)
	}

	s := &Server{
		opts:      opts,
		version:   opts.Version,
		bootstrap: token,
		assets:    assetsFS(),
		sessions:  make(map[string]*session),
	}
	s.proxy = newProxy(opts)
	if s.opts.DoctorEnv == nil {
		s.opts.DoctorEnv = func() doctor.Env {
			env := doctor.DefaultEnv(s.version)
			env.Client = &proxyLister{p: s.proxy}
			return env
		}
	}
	s.mux = s.buildMux()
	return s, nil
}

// Listen binds the literal IPv4 loopback address 127.0.0.1 on the configured
// port (0 lets the OS pick a free port).
func (s *Server) Listen() (net.Listener, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", s.opts.Port))
	if err != nil {
		return nil, err
	}
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		ln.Close()
		return nil, fmt.Errorf("unexpected listener address %q", ln.Addr())
	}
	s.setPort(addr.Port)
	return ln, nil
}

func (s *Server) setPort(port int) {
	s.port = port
	s.host = fmt.Sprintf("127.0.0.1:%d", port)
	s.origin = "http://" + s.host
}

// Port returns the bound port, or the configured port before Listen.
func (s *Server) Port() int {
	if s.port != 0 {
		return s.port
	}
	return s.opts.Port
}

// Origin returns the loopback origin the server expects in Origin headers.
func (s *Server) Origin() string { return s.origin }

// URL returns the launch URL with the single-use bootstrap token in the
// fragment, never the query string.
func (s *Server) URL() string {
	return fmt.Sprintf("%s/#token=%s", s.origin, s.bootstrap)
}

// Handler returns the HTTP handler for the server.
func (s *Server) Handler() http.Handler { return s }

// ServeHTTP enforces the Host check and security headers on every request.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w, r.URL.Path)
	if s.host == "" || r.Host != s.host {
		http.Error(w, "invalid Host header", http.StatusForbidden)
		return
	}
	s.mux.ServeHTTP(w, r)
}

func setSecurityHeaders(w http.ResponseWriter, path string) {
	h := w.Header()
	h.Set("Content-Security-Policy", contentSecurityPolicy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	if strings.HasPrefix(path, "/api/") {
		h.Set("Cache-Control", "no-store")
	}
}

func (s *Server) buildMux() *http.ServeMux {
	mux := http.NewServeMux()

	mux.HandleFunc("POST /api/session", s.handleCreateSession)
	mux.HandleFunc("GET /api/session", s.requireRead(s.handleGetSession))

	mux.HandleFunc("GET /api/jobs", s.requireRead(s.proxy.handleListJobs))
	mux.HandleFunc("POST /api/jobs", s.requireWrite(s.proxy.handleAddJob))
	mux.HandleFunc("GET /api/jobs/{id}", s.requireRead(s.proxy.handleGetJob))
	mux.HandleFunc("DELETE /api/jobs/{id}", s.requireWrite(s.proxy.handleRemoveJob))
	mux.HandleFunc("POST /api/jobs/{id}/sync", s.requireWrite(s.proxy.handleJobAction("sync")))
	mux.HandleFunc("POST /api/jobs/{id}/pause", s.requireWrite(s.proxy.handleJobAction("pause")))
	mux.HandleFunc("POST /api/jobs/{id}/resume", s.requireWrite(s.proxy.handleJobAction("resume")))
	mux.HandleFunc("POST /api/jobs/{id}/reload", s.requireWrite(s.proxy.handleReloadJob))
	mux.HandleFunc("PUT /api/jobs/{id}/config", s.requireWrite(s.proxy.handleUpdateJobConfig))
	mux.HandleFunc("GET /api/jobs/{id}/config", s.requireRead(s.proxy.handleGetJobConfig))
	mux.HandleFunc("GET /api/jobs/{id}/history", s.requireRead(s.proxy.handleJobHistory))
	mux.HandleFunc("POST /api/jobs/{id}/open-destination", s.requireWrite(s.proxy.handleOpenDestination))

	mux.HandleFunc("POST /api/configs", s.requireWrite(s.proxy.handleCreateConfig))
	mux.HandleFunc("POST /api/test", s.requireWrite(s.proxy.handleTestConfig))
	mux.HandleFunc("GET /api/doctor", s.requireRead(s.handleDoctor))
	mux.HandleFunc("GET /api/logs", s.requireRead(s.proxy.handleLogs))
	mux.HandleFunc("GET /api/events", s.requireRead(s.proxy.handleEvents))

	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.HandleFunc("GET /index.html", s.handleIndex)
	mux.HandleFunc("GET /favicon.ico", s.handleFavicon)
	mux.HandleFunc("GET /assets/{file}", s.handleAsset)

	return mux
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(s.assets, "index.html")
	if err != nil {
		http.Error(w, "index not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}

func (s *Server) handleFavicon(w http.ResponseWriter, r *http.Request) {
	s.serveAsset(w, "logo-mark.svg")
}

func (s *Server) handleAsset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	if name == "" || strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") {
		http.NotFound(w, r)
		return
	}
	s.serveAsset(w, name)
}

func (s *Server) serveAsset(w http.ResponseWriter, name string) {
	data, err := fs.ReadFile(s.assets, name)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	ct := mime.TypeByExtension(filepath.Ext(name))
	switch strings.ToLower(filepath.Ext(name)) {
	case ".html":
		ct = "text/html; charset=utf-8"
	case ".css":
		ct = "text/css; charset=utf-8"
	case ".js":
		ct = "text/javascript; charset=utf-8"
	case ".svg":
		ct = "image/svg+xml"
	}
	if ct == "" {
		ct = http.DetectContentType(data)
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}

func (s *Server) handleDoctor(w http.ResponseWriter, r *http.Request) {
	env := s.opts.DoctorEnv()
	if env.Version == "" {
		env.Version = s.version
	}
	writeJSON(w, http.StatusOK, doctor.RunChecks(env))
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("token") != "" {
		http.Error(w, "token must be sent in the request body or Authorization header", http.StatusBadRequest)
		return
	}
	if r.Header.Get("Origin") != s.origin {
		http.Error(w, "invalid origin", http.StatusForbidden)
		return
	}

	token, err := sessionTokenFromRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	s.mu.Lock()
	matched := s.bootstrap != "" && subtle.ConstantTimeCompare([]byte(token), []byte(s.bootstrap)) == 1
	if !matched {
		s.mu.Unlock()
		http.Error(w, "invalid or already used bootstrap token", http.StatusUnauthorized)
		return
	}
	s.bootstrap = ""
	sessionID, err := randomToken()
	if err != nil {
		s.mu.Unlock()
		http.Error(w, "generate session", http.StatusInternalServerError)
		return
	}
	csrf, err := randomToken()
	if err != nil {
		s.mu.Unlock()
		http.Error(w, "generate csrf token", http.StatusInternalServerError)
		return
	}
	s.sessions[sessionID] = &session{csrf: csrf}
	s.mu.Unlock()

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    sessionID,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, http.StatusOK, sessionResponse{CSRFToken: csrf})
}

func sessionTokenFromRequest(r *http.Request) (string, error) {
	if auth := r.Header.Get("Authorization"); auth != "" {
		const prefix = "Bearer "
		if len(auth) <= len(prefix) || !strings.EqualFold(auth[:len(prefix)], prefix) {
			return "", fmt.Errorf("invalid Authorization header")
		}
		token := strings.TrimSpace(auth[len(prefix):])
		if token == "" {
			return "", fmt.Errorf("missing bootstrap token")
		}
		return token, nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4096))
	if err != nil {
		return "", fmt.Errorf("read session request body")
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return "", fmt.Errorf("missing bootstrap token")
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return "", fmt.Errorf("invalid JSON body")
	}
	if strings.TrimSpace(req.Token) == "" {
		return "", fmt.Errorf("missing bootstrap token")
	}
	return req.Token, nil
}

type sessionResponse struct {
	CSRFToken string `json:"csrf_token"`
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r)
	if sess == nil {
		http.Error(w, "session required", http.StatusUnauthorized)
		return
	}
	writeJSON(w, http.StatusOK, sessionResponse{CSRFToken: sess.csrf})
}

func (s *Server) lookupSession(r *http.Request) *session {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[cookie.Value]
}

func (s *Server) requireRead(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess := s.lookupSession(r)
		if sess == nil {
			http.Error(w, "session required", http.StatusUnauthorized)
			return
		}
		ctx := context.WithValue(r.Context(), sessionContextKey{}, sess)
		h(w, r.WithContext(ctx))
	}
}

func (s *Server) requireWrite(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess := s.lookupSession(r)
		if sess == nil {
			http.Error(w, "session required", http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Origin") != s.origin {
			http.Error(w, "invalid origin", http.StatusForbidden)
			return
		}
		csrf := r.Header.Get("X-CSRF-Token")
		if csrf == "" || subtle.ConstantTimeCompare([]byte(csrf), []byte(sess.csrf)) != 1 {
			http.Error(w, "invalid csrf token", http.StatusForbidden)
			return
		}
		ctx := context.WithValue(r.Context(), sessionContextKey{}, sess)
		h(w, r.WithContext(ctx))
	}
}

func sessionFromContext(r *http.Request) *session {
	sess, _ := r.Context().Value(sessionContextKey{}).(*session)
	return sess
}

func randomToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

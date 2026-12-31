package apiclient

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/r1chjames/sftp-sync/internal/daemon"
)

// newTestClient points a client at an httptest server instead of the real Unix
// socket, so no daemon, socket, or home directory is required.
func newTestClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &Client{http: srv.Client(), baseURL: srv.URL}
}

func TestListJobsSuccess(t *testing.T) {
	body := `[{"id":"aaaaaaaa","config_path":"/tmp/a.yaml","status":{"phase":"idle","files_total":2,"bytes_total":10,"bytes_completed":5}}]`
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/jobs" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(body))
	})

	jobs, err := c.ListJobs()
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	if len(jobs) != 1 || jobs[0].ID != "aaaaaaaa" {
		t.Fatalf("jobs = %+v", jobs)
	}
	if jobs[0].Status.Phase != "idle" || jobs[0].Status.BytesTotal != 10 || jobs[0].Status.BytesCompleted != 5 {
		t.Fatalf("status = %+v", jobs[0].Status)
	}
}

func TestListJobsReturnsDaemonErrorOnNon2xx(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "registry unavailable", http.StatusInternalServerError)
	})

	_, err := c.ListJobs()
	if err == nil {
		t.Fatal("ListJobs returned nil error for a 500 response")
	}
	if !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "registry unavailable") {
		t.Fatalf("error = %v, want status code and daemon message", err)
	}
}

func TestListJobsRejectsMalformedJSON(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"not":"an array"`))
	})

	_, err := c.ListJobs()
	if err == nil {
		t.Fatal("ListJobs returned nil error for malformed JSON")
	}
	if !strings.Contains(err.Error(), "decode") {
		t.Fatalf("error = %v, want a decode error", err)
	}
}

func TestJobHistorySuccess(t *testing.T) {
	body := `{"items":[{"time":"2026-01-02T03:04:05Z","path":"/photos/a.jpg","outcome":"renamed","bytes":12,"detail":"a-2.jpg"}],"next_cursor":"next1"}`
	var gotPath, gotMethod, gotQuery string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod, gotQuery = r.URL.Path, r.Method, r.URL.RawQuery
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(body))
	})

	page, err := c.JobHistory("abc12345", "renamed", 25, "abc")
	if err != nil {
		t.Fatalf("JobHistory: %v", err)
	}
	if gotMethod != http.MethodGet || gotPath != "/jobs/abc12345/history" {
		t.Fatalf("request = %s %s, want GET /jobs/abc12345/history", gotMethod, gotPath)
	}
	for _, want := range []string{"outcome=renamed", "limit=25", "cursor=abc"} {
		if !strings.Contains(gotQuery, want) {
			t.Fatalf("query = %q, want %s", gotQuery, want)
		}
	}
	if page.NextCursor != "next1" || len(page.Items) != 1 {
		t.Fatalf("page = %+v", page)
	}
	entry := page.Items[0]
	if entry.Path != "/photos/a.jpg" || entry.Outcome != "renamed" || entry.Bytes != 12 || entry.Detail != "a-2.jpg" {
		t.Fatalf("entry = %+v", entry)
	}
	if entry.Time.Format("2006-01-02T15:04:05Z") != "2026-01-02T03:04:05Z" {
		t.Fatalf("time = %v", entry.Time)
	}

	var emptyQuery string
	empty := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		emptyQuery = r.URL.RawQuery
		w.Write([]byte(`{"items":[]}`))
	})
	if _, err := empty.JobHistory("abc12345", "", 0, ""); err != nil {
		t.Fatalf("JobHistory with empty filters: %v", err)
	}
	if emptyQuery != "" {
		t.Fatalf("query = %q, want no params when filters are empty", emptyQuery)
	}
}

func TestJobHistoryNotFound(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "job not found", http.StatusNotFound)
	})

	_, err := c.JobHistory("abc12345", "", 0, "")
	if err == nil {
		t.Fatal("JobHistory returned nil error for a 404 response")
	}
	if !strings.Contains(err.Error(), "abc12345") || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("error = %v, want job id and not found", err)
	}
}

func TestJobHistoryDaemonError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid outcome", http.StatusBadRequest)
	})

	_, err := c.JobHistory("abc12345", "bogus", 0, "")
	if err == nil {
		t.Fatal("JobHistory returned nil error for a 400 response")
	}
	if !strings.Contains(err.Error(), "400") || !strings.Contains(err.Error(), "invalid outcome") {
		t.Fatalf("error = %v, want status code and daemon message", err)
	}
}

func TestJobHistoryRejectsMalformedJSON(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"items":[`))
	})

	_, err := c.JobHistory("abc12345", "", 0, "")
	if err == nil {
		t.Fatal("JobHistory returned nil error for malformed JSON")
	}
	if !strings.Contains(err.Error(), "decode") {
		t.Fatalf("error = %v, want a decode error", err)
	}
}

func TestAddJobValidatesStatus(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "load config: no such file", http.StatusInternalServerError)
	})

	_, err := c.AddJob("/tmp/missing.yaml")
	if err == nil {
		t.Fatal("AddJob returned nil error for a 500 response")
	}
	if !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "no such file") {
		t.Fatalf("error = %v, want status code and daemon message", err)
	}
}

func TestRemoveJobSuccess(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	if err := c.RemoveJob("abc12345"); err != nil {
		t.Fatalf("RemoveJob: %v", err)
	}
}

func TestRemoveJobNotFound(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "job not found", http.StatusNotFound)
	})

	err := c.RemoveJob("abc12345")
	if err == nil {
		t.Fatal("RemoveJob returned nil error for a 404 response")
	}
	if !strings.Contains(err.Error(), "not found") || !strings.Contains(err.Error(), "abc12345") {
		t.Fatalf("error = %v, want job id and not found", err)
	}
}

func TestRemoveJobServerError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "save registry: permission denied", http.StatusInternalServerError)
	})

	err := c.RemoveJob("abc12345")
	if err == nil {
		t.Fatal("RemoveJob returned nil error for a 500 response")
	}
	if !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("error = %v, want status code and daemon message", err)
	}
}

func TestShutdownValidatesStatus(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	if err := c.Shutdown(); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	failing := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "already shutting down", http.StatusServiceUnavailable)
	})
	if err := failing.Shutdown(); err == nil {
		t.Fatal("Shutdown returned nil error for a 503 response")
	} else if !strings.Contains(err.Error(), "503") {
		t.Fatalf("error = %v, want status code", err)
	}
}

func TestPingValidatesStatus(t *testing.T) {
	healthy := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("[]"))
	})
	if err := healthy.Ping(); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	unhealthy := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not ready", http.StatusInternalServerError)
	})
	if err := unhealthy.Ping(); err == nil {
		t.Fatal("Ping returned nil error for a 500 response")
	}
}

func TestResponseErrorFallsBackToStatusText(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})

	_, err := c.ListJobs()
	if err == nil {
		t.Fatal("ListJobs returned nil error for a 403 response")
	}
	if !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "Forbidden") {
		t.Fatalf("error = %v, want status code and status text", err)
	}
}

func TestJobControlMethods(t *testing.T) {
	tests := []struct {
		name   string
		method func(*Client) (daemon.JobResponse, error)
		path   string
	}{
		{"sync", func(c *Client) (daemon.JobResponse, error) { return c.SyncJob("abc12345") }, "/jobs/abc12345/sync"},
		{"pause", func(c *Client) (daemon.JobResponse, error) { return c.PauseJob("abc12345") }, "/jobs/abc12345/pause"},
		{"resume", func(c *Client) (daemon.JobResponse, error) { return c.ResumeJob("abc12345") }, "/jobs/abc12345/resume"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotPath, gotMethod string
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				gotPath, gotMethod = r.URL.Path, r.Method
				w.WriteHeader(http.StatusAccepted)
				w.Write([]byte(`{"id":"abc12345","status":{"phase":"paused"}}`))
			})

			job, err := tt.method(c)
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			if gotPath != tt.path || gotMethod != http.MethodPost {
				t.Fatalf("request = %s %s, want POST %s", gotMethod, gotPath, tt.path)
			}
			if job.ID != "abc12345" || job.Status.Phase != "paused" {
				t.Fatalf("job = %+v", job)
			}
		})
	}
}

func TestJobControlNotFound(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "job abc12345 not found", http.StatusNotFound)
	})

	for _, call := range []func() (daemon.JobResponse, error){
		func() (daemon.JobResponse, error) { return c.SyncJob("abc12345") },
		func() (daemon.JobResponse, error) { return c.PauseJob("abc12345") },
		func() (daemon.JobResponse, error) { return c.ResumeJob("abc12345") },
	} {
		if _, err := call(); err == nil {
			t.Fatal("call returned nil error for a 404 response")
		} else if !strings.Contains(err.Error(), "not found") || !strings.Contains(err.Error(), "abc12345") {
			t.Fatalf("error = %v, want job ID and not found", err)
		}
	}
}

func TestJobControlDaemonError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "job is shutting down", http.StatusConflict)
	})

	_, err := c.PauseJob("abc12345")
	if err == nil {
		t.Fatal("PauseJob returned nil error for a 409 response")
	}
	if !strings.Contains(err.Error(), "409") || !strings.Contains(err.Error(), "shutting down") {
		t.Fatalf("error = %v, want status code and daemon message", err)
	}
}

func TestReloadJobSuccess(t *testing.T) {
	var gotPath, gotMethod string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod = r.URL.Path, r.Method
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"id":"abc12345","name":"Photos","status":{"phase":"idle"}}`))
	})

	job, err := c.ReloadJob("abc12345")
	if err != nil {
		t.Fatalf("ReloadJob: %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/jobs/abc12345/reload" {
		t.Fatalf("request = %s %s, want POST /jobs/abc12345/reload", gotMethod, gotPath)
	}
	if job.ID != "abc12345" || job.Name != "Photos" || job.Status.Phase != "idle" {
		t.Fatalf("job = %+v", job)
	}
}

func TestReloadJobErrors(t *testing.T) {
	notFound := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "job abc12345 not found", http.StatusNotFound)
	})
	if _, err := notFound.ReloadJob("abc12345"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("not found error = %v", err)
	}

	invalid := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid config: sftp.host is required", http.StatusBadRequest)
	})
	if _, err := invalid.ReloadJob("abc12345"); err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("invalid config error = %v", err)
	}

	unexpected := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		w.Write([]byte(`{"id":"abc12345"}`))
	})
	if _, err := unexpected.ReloadJob("abc12345"); err == nil {
		t.Fatal("ReloadJob accepted a 202 response where 200 is required")
	}
}

func TestUpdateJobConfigSuccess(t *testing.T) {
	var gotPath, gotMethod, gotBody string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod = r.URL.Path, r.Method
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"id":"abc12345","name":"Updated","status":{"phase":"idle"}}`))
	})

	job, err := c.UpdateJobConfig("abc12345", []byte("name: Updated\n"))
	if err != nil {
		t.Fatalf("UpdateJobConfig: %v", err)
	}
	if gotMethod != http.MethodPut || gotPath != "/jobs/abc12345/config" {
		t.Fatalf("request = %s %s, want PUT /jobs/abc12345/config", gotMethod, gotPath)
	}
	if gotBody != "name: Updated\n" {
		t.Fatalf("body = %q", gotBody)
	}
	if job.ID != "abc12345" || job.Name != "Updated" {
		t.Fatalf("job = %+v", job)
	}
}

func TestUpdateJobConfigErrors(t *testing.T) {
	notFound := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "job abc12345 not found", http.StatusNotFound)
	})
	if _, err := notFound.UpdateJobConfig("abc12345", []byte("name: x\n")); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("not found error = %v", err)
	}

	invalid := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "invalid config: sftp.host is required", http.StatusBadRequest)
	})
	if _, err := invalid.UpdateJobConfig("abc12345", []byte("bad")); err == nil || !strings.Contains(err.Error(), "invalid config") {
		t.Fatalf("invalid config error = %v", err)
	}

	unexpected := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"id":"abc12345"}`))
	})
	if _, err := unexpected.UpdateJobConfig("abc12345", []byte("name: x\n")); err == nil {
		t.Fatal("UpdateJobConfig accepted a 201 response where 200 is required")
	}
}

func TestJobControlRejectsUnexpectedSuccessCode(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"id":"abc12345"}`))
	})

	if _, err := c.SyncJob("abc12345"); err == nil {
		t.Fatal("SyncJob accepted a 200 response where 202 is required")
	}
}

func TestTransportErrorIsReturned(t *testing.T) {
	c := &Client{http: &http.Client{}, baseURL: "http://127.0.0.1:1"}

	_, err := c.ListJobs()
	if err == nil {
		t.Fatal("ListJobs returned nil error for an unreachable daemon")
	}
	var unreachable *UnreachableError
	if !errors.As(err, &unreachable) {
		t.Fatalf("error = %v, want an UnreachableError so callers can tell it from a daemon error", err)
	}
}

func TestTransportErrorFromControlMethods(t *testing.T) {
	c := &Client{http: &http.Client{}, baseURL: "http://127.0.0.1:1"}

	for _, call := range []func() error{
		func() error { _, err := c.SyncJob("abc12345"); return err },
		func() error { _, err := c.PauseJob("abc12345"); return err },
		func() error { _, err := c.ResumeJob("abc12345"); return err },
		func() error { _, err := c.ReloadJob("abc12345"); return err },
		func() error { _, err := c.UpdateJobConfig("abc12345", []byte("name: x\n")); return err },
		func() error { _, err := c.JobHistory("abc12345", "", 0, ""); return err },
		func() error { return c.Shutdown() },
		func() error { return c.Ping() },
	} {
		err := call()
		if err == nil {
			t.Fatal("call returned nil error for an unreachable daemon")
		}
		var unreachable *UnreachableError
		if !errors.As(err, &unreachable) {
			t.Fatalf("error = %v, want an UnreachableError", err)
		}
	}
}

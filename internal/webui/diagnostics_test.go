package webui

import (
	"net/http"
	"strings"
	"testing"
)

func TestEmbeddedViewsAssetServedCleanly(t *testing.T) {
	_, base := newWebTest(t, &fakeDaemon{}, Options{})
	resp := doRequest(t, http.DefaultClient, http.MethodGet, base+"/assets/views.js", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /assets/views.js status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Fatalf("views.js Content-Type = %q, want text/javascript", ct)
	}
	assertSecurityHeaders(t, resp, false)
	body := readAll(t, resp)
	for _, forbidden := range []string{
		"http://", "https://", "innerHTML", "outerHTML", "insertAdjacentHTML",
		"eval(", "new Function", "onclick=", "onerror=", "onload=",
	} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("views.js contains forbidden %q", forbidden)
		}
	}
	for _, want := range []string{
		"/api/jobs", "/history", "/api/logs", "/api/doctor",
		"buildActivityView", "buildLogsView", "buildDiagnosticsView",
		"URL.createObjectURL", "URL.revokeObjectURL",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("views.js missing %q", want)
		}
	}

	resp = doRequest(t, http.DefaultClient, http.MethodGet, base+"/assets/app.js", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /assets/app.js status = %d, want 200", resp.StatusCode)
	}
	appJS := readAll(t, resp)
	for _, want := range []string{"./views.js", "./wizard.js", "#token=", "/api/session"} {
		if !strings.Contains(appJS, want) {
			t.Fatalf("app.js missing %q", want)
		}
	}
}

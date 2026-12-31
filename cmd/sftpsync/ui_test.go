package main

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func withUIEnv(t *testing.T, env uiEnv) {
	t.Helper()
	old := uiEnvForCLI
	uiEnvForCLI = func() uiEnv { return env }
	t.Cleanup(func() { uiEnvForCLI = old })
}

// canceledSignals returns an already-cancelled context so runUI exits after
// starting the server without waiting for a real signal.
func canceledSignals() (context.Context, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx, func() {}
}

func TestUsageListsUICommand(t *testing.T) {
	for _, want := range []string{"  ui [--port <p>] [--no-open]", "serve the local Web UI on 127.0.0.1"} {
		if !strings.Contains(usageText, want) {
			t.Fatalf("usageText missing %q:\n%s", want, usageText)
		}
	}
}

func TestOpenBrowserArgv(t *testing.T) {
	for _, tt := range []struct {
		goos string
		want string
	}{
		{"linux", "xdg-open"},
		{"darwin", "open"},
	} {
		var gotName string
		var gotArgs []string
		run := func(name string, args ...string) error {
			gotName = name
			gotArgs = append([]string{}, args...)
			return nil
		}
		target := "http://127.0.0.1:1234/#token=abc"
		if err := openBrowserArgv(tt.goos, run, target); err != nil {
			t.Fatal(err)
		}
		if gotName != tt.want {
			t.Fatalf("goos %s opener = %q, want %q", tt.goos, gotName, tt.want)
		}
		if len(gotArgs) != 1 || gotArgs[0] != target {
			t.Fatalf("goos %s args = %v, want [%s]", tt.goos, gotArgs, target)
		}
	}
}

func TestRunUIPrintsURLFragmentAndOpensBrowser(t *testing.T) {
	var opened []string
	env := uiEnv{
		OpenBrowser: func(u string) error {
			opened = append(opened, u)
			// The URL must not contain a query string.
			parsed, err := url.Parse(u)
			if err != nil {
				return err
			}
			if parsed.RawQuery != "" {
				t.Errorf("launch URL has query string: %q", u)
			}
			if !strings.HasPrefix(u, "http://127.0.0.1:") || !strings.Contains(u, "/#token=") {
				t.Errorf("launch URL = %q, want http://127.0.0.1:<port>/#token=<token>", u)
			}
			token := strings.SplitN(u, "/#token=", 2)[1]
			if len(token) < 32 {
				t.Errorf("bootstrap token length = %d, want >= 32", len(token))
			}
			return nil
		},
		Signals: canceledSignals,
	}
	withUIEnv(t, env)

	var stdOut, stdErr bytes.Buffer
	code := runUI(nil, &stdOut, &stdErr)
	if code != exitOK {
		t.Fatalf("runUI exit code = %d, want %d (stderr %q)", code, exitOK, stdErr.String())
	}
	if stdErr.String() != "" {
		t.Fatalf("stderr = %q, want no output", stdErr.String())
	}
	printed := strings.TrimSpace(stdOut.String())
	if printed == "" {
		t.Fatal("no URL printed to stdout")
	}
	if len(opened) != 1 {
		t.Fatalf("OpenBrowser called %d times, want 1", len(opened))
	}
	if opened[0] != printed {
		t.Fatalf("opened URL = %q, want printed URL %q", opened[0], printed)
	}
}

func TestRunUINoOpenSkipsBrowser(t *testing.T) {
	called := false
	withUIEnv(t, uiEnv{
		OpenBrowser: func(string) error {
			called = true
			return nil
		},
		Signals: canceledSignals,
	})
	var stdOut, stdErr bytes.Buffer
	if code := runUI([]string{"--no-open"}, &stdOut, &stdErr); code != exitOK {
		t.Fatalf("runUI --no-open exit = %d, want %d (stderr %q)", code, exitOK, stdErr.String())
	}
	if called {
		t.Fatal("OpenBrowser was called with --no-open")
	}
	if !strings.Contains(stdOut.String(), "/#token=") {
		t.Fatalf("stdout = %q, want launch URL", stdOut.String())
	}
}

func TestRunUIServesAndShutsDownCleanly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := false
	withUIEnv(t, uiEnv{
		OpenBrowser: func(u string) error {
			base := strings.SplitN(u, "/#", 2)[0]
			resp, err := http.Get(base + "/")
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("GET / status = %d, want 200", resp.StatusCode)
			}
			served = true
			cancel()
			return nil
		},
		Signals: func() (context.Context, func()) {
			return ctx, func() {}
		},
	})
	var stdOut, stdErr bytes.Buffer
	code := runUI([]string{"--port", "0"}, &stdOut, &stdErr)
	if code != exitOK {
		t.Fatalf("runUI exit = %d, want %d (stderr %q)", code, exitOK, stdErr.String())
	}
	if !served {
		t.Fatal("browser callback did not reach the running server")
	}
	if !strings.Contains(stdOut.String(), "http://127.0.0.1:") {
		t.Fatalf("stdout = %q, want loopback URL", stdOut.String())
	}
}

func TestRunUIRejectsBadFlagsAndArgs(t *testing.T) {
	withUIEnv(t, uiEnv{
		OpenBrowser: func(string) error {
			t.Error("OpenBrowser must not be called on usage errors")
			return nil
		},
		Signals: canceledSignals,
	})
	cases := [][]string{
		{"--bogus"},
		{"extra"},
		{"--port", "70000"},
		{"--port", "-1"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var stdOut, stdErr bytes.Buffer
			code := runUI(args, &stdOut, &stdErr)
			if code != exitUsage {
				t.Fatalf("exit code = %d, want %d", code, exitUsage)
			}
			if stdOut.String() != "" {
				t.Fatalf("stdout = %q, want no output", stdOut.String())
			}
			if !strings.Contains(stdErr.String(), "usage: sftpsync ui") {
				t.Fatalf("stderr = %q, want usage line", stdErr.String())
			}
		})
	}
}

func TestRunUIWarnsWhenBrowserOpenFails(t *testing.T) {
	withUIEnv(t, uiEnv{
		OpenBrowser: func(string) error {
			return context.DeadlineExceeded
		},
		Signals: canceledSignals,
	})
	var stdOut, stdErr bytes.Buffer
	code := runUI([]string{"--port", "0"}, &stdOut, &stdErr)
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d", code, exitOK)
	}
	if !strings.Contains(stdErr.String(), "could not open browser") {
		t.Fatalf("stderr = %q, want browser warning", stdErr.String())
	}
}

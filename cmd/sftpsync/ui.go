package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/r1chjames/sftp-sync/internal/webui"
)

type uiEnv struct {
	Stdout      io.Writer
	Stderr      io.Writer
	OpenBrowser func(url string) error
	Signals     func() (context.Context, func())
}

var uiEnvForCLI = defaultUIEnv

func defaultUIEnv() uiEnv {
	return uiEnv{
		Stdout:      os.Stdout,
		Stderr:      os.Stderr,
		OpenBrowser: defaultOpenBrowser,
		Signals: func() (context.Context, func()) {
			return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		},
	}
}

func defaultOpenBrowser(url string) error {
	return openBrowserArgv(runtime.GOOS, func(name string, args ...string) error {
		return exec.Command(name, args...).Start()
	}, url)
}

// openBrowserArgv chooses the platform opener and passes the URL as a single
// argv element, never through a shell.
func openBrowserArgv(goos string, run func(name string, args ...string) error, url string) error {
	name := "xdg-open"
	if goos == "darwin" {
		name = "open"
	}
	return run(name, url)
}

func runUI(args []string, stdout, stderr io.Writer) int {
	const usage = "ui [--port <p>] [--no-open]"

	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var port int
	var noOpen bool
	fs.IntVar(&port, "port", 0, "loopback port (0 chooses a free port)")
	fs.BoolVar(&noOpen, "no-open", false, "do not open the browser")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stderr, usageText)
			return exitOK
		}
		fmt.Fprintf(stderr, "ui: %v\n", err)
		return usageError(stderr, usage)
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "ui: unexpected argument: %s\n", fs.Arg(0))
		return usageError(stderr, usage)
	}
	if port < 0 || port > 65535 {
		fmt.Fprintln(stderr, "ui: --port must be between 0 and 65535")
		return usageError(stderr, usage)
	}

	env := uiEnvForCLI()
	env.Stdout = stdout
	env.Stderr = stderr
	return runUIEnv(env, port, noOpen)
}

func runUIEnv(env uiEnv, port int, noOpen bool) int {
	if env.Stdout == nil {
		env.Stdout = os.Stdout
	}
	if env.Stderr == nil {
		env.Stderr = os.Stderr
	}
	if env.OpenBrowser == nil {
		env.OpenBrowser = defaultOpenBrowser
	}
	if env.Signals == nil {
		env.Signals = defaultUIEnv().Signals
	}

	ctx, cancel := env.Signals()
	defer cancel()

	srv, err := webui.New(webui.Options{Port: port, Version: version})
	if err != nil {
		return failedf(env.Stderr, "ui: %v", err)
	}
	ln, err := srv.Listen()
	if err != nil {
		return failedf(env.Stderr, "ui: listen 127.0.0.1:%d: %v", port, err)
	}
	httpServer := &http.Server{Handler: srv.Handler()}
	errCh := make(chan error, 1)
	go func() {
		errCh <- httpServer.Serve(ln)
	}()

	url := srv.URL()
	fmt.Fprintln(env.Stdout, url)

	if !noOpen {
		if err := env.OpenBrowser(url); err != nil {
			fmt.Fprintf(env.Stderr, "ui: could not open browser: %v\n", err)
		}
	}

	select {
	case <-ctx.Done():
		shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancelShutdown()
		_ = httpServer.Shutdown(shutdownCtx)
		serveErr := <-errCh
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) && !errors.Is(serveErr, net.ErrClosed) {
			return failedf(env.Stderr, "ui: %v", serveErr)
		}
		return exitOK
	case serveErr := <-errCh:
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			return failedf(env.Stderr, "ui: %v", serveErr)
		}
		return exitOK
	}
}

package main

import (
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/r1chjames/sftp-sync/internal/daemon"
)

// version is stamped at release time via -X main.version.
var version = "dev"

func main() {
	if printVersionIfAsked(os.Args[1:], os.Stdout) {
		return
	}
	logFormat, logLevel, err := parseLogFlags(os.Args[1:], os.Stderr)
	if err != nil {
		os.Exit(2)
	}
	logger, err := newLogger(os.Stderr, logFormat, logLevel)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	d := daemon.New()
	if err := d.Start(); err != nil {
		logger.Error("daemon start failed", "error", err)
		os.Exit(1)
	}

	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		<-sig
		logger.Info("signal received, shutting down")
		d.Shutdown()
	}()

	if err := d.ServeAPI(); err != nil {
		logger.Error("API server failed", "error", err)
		os.Exit(1)
	}
	logger.Info("daemon stopped")
}

func parseLogFlags(args []string, stderr io.Writer) (string, string, error) {
	fs := flag.NewFlagSet("sftpsyncd", flag.ContinueOnError)
	fs.SetOutput(stderr)
	format := fs.String("log-format", "text", "log format: text or json")
	level := fs.String("log-level", "info", "log level: debug, info, warn, or error")
	if err := fs.Parse(args); err != nil {
		return "", "", err
	}
	if fs.NArg() > 0 {
		err := fmt.Errorf("unexpected positional arguments: %s", strings.Join(fs.Args(), " "))
		fmt.Fprintln(stderr, err)
		return "", "", err
	}
	if _, err := parseLogOptions(*format, *level); err != nil {
		fmt.Fprintln(stderr, err)
		return "", "", err
	}
	return *format, *level, nil
}

func parseLogOptions(format, level string) (slog.Level, error) {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "info":
		lvl = slog.LevelInfo
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		return 0, fmt.Errorf("invalid log level %q (want debug, info, warn, or error)", level)
	}

	switch strings.ToLower(format) {
	case "text", "json":
		return lvl, nil
	default:
		return 0, fmt.Errorf("invalid log format %q (want text or json)", format)
	}
}

func newLogger(w io.Writer, format, level string) (*slog.Logger, error) {
	lvl, err := parseLogOptions(format, level)
	if err != nil {
		return nil, err
	}
	opts := &slog.HandlerOptions{Level: lvl}
	var handler slog.Handler
	switch strings.ToLower(format) {
	case "text":
		handler = slog.NewTextHandler(w, opts)
	case "json":
		handler = slog.NewJSONHandler(w, opts)
	}
	logger := slog.New(handler)
	slog.SetDefault(logger)
	return logger, nil
}

// printVersionIfAsked prints the version and reports whether it did, so the
// daemon exits before touching the registry, socket, or jobs.
func printVersionIfAsked(args []string, stdout io.Writer) bool {
	for _, arg := range args {
		if arg == "--version" || arg == "-version" {
			fmt.Fprintln(stdout, version)
			return true
		}
	}
	return false
}

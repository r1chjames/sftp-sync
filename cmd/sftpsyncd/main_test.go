package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestPrintVersionIfAsked(t *testing.T) {
	for _, args := range [][]string{{"--version"}, {"-version"}} {
		t.Run(args[0], func(t *testing.T) {
			var out bytes.Buffer
			if !printVersionIfAsked(args, &out) {
				t.Fatal("printVersionIfAsked returned false, want true")
			}
			if out.String() != version+"\n" {
				t.Fatalf("output = %q, want %q", out.String(), version+"\n")
			}
		})
	}
}

func TestPrintVersionIfAskedIgnoresOtherArgs(t *testing.T) {
	var out bytes.Buffer
	if printVersionIfAsked([]string{"--config", "x.yaml"}, &out) {
		t.Fatal("printVersionIfAsked returned true for unrelated args")
	}
	if out.String() != "" {
		t.Fatalf("output = %q, want no output", out.String())
	}
}

func TestNewLoggerTextOutput(t *testing.T) {
	var out bytes.Buffer
	logger, err := newLogger(&out, "text", "info")
	if err != nil {
		t.Fatalf("newLogger returned error: %v", err)
	}
	logger.Info("sync complete", "job_id", "abc123")

	got := out.String()
	if !strings.Contains(got, "msg=\"sync complete\"") {
		t.Errorf("text output missing message: %q", got)
	}
	if !strings.Contains(got, "job_id=abc123") {
		t.Errorf("text output missing job_id: %q", got)
	}
}

func TestNewLoggerJSONOutput(t *testing.T) {
	var out bytes.Buffer
	logger, err := newLogger(&out, "json", "info")
	if err != nil {
		t.Fatalf("newLogger returned error: %v", err)
	}
	logger.Info("sync complete", "job_id", "abc123")

	var record map[string]any
	if err := json.Unmarshal(out.Bytes(), &record); err != nil {
		t.Fatalf("JSON output is invalid: %v\noutput: %s", err, out.String())
	}
	if record["msg"] != "sync complete" {
		t.Errorf("msg = %v, want sync complete", record["msg"])
	}
	if record["job_id"] != "abc123" {
		t.Errorf("job_id = %v, want abc123", record["job_id"])
	}
	if _, ok := record["level"]; !ok {
		t.Error("JSON output missing level")
	}
	if _, ok := record["time"]; !ok {
		t.Error("JSON output missing time")
	}
}

func TestNewLoggerLevelFiltering(t *testing.T) {
	var out bytes.Buffer
	logger, err := newLogger(&out, "text", "WARN")
	if err != nil {
		t.Fatalf("newLogger returned error: %v", err)
	}
	logger.Debug("debug message")
	logger.Info("info message")
	logger.Warn("warn message")

	got := out.String()
	if strings.Contains(got, "debug message") || strings.Contains(got, "info message") {
		t.Errorf("debug and info messages were not suppressed: %q", got)
	}
	if !strings.Contains(got, "warn message") {
		t.Errorf("warn message was suppressed: %q", got)
	}
}

func TestNewLoggerRejectsInvalidOptions(t *testing.T) {
	for _, tt := range []struct {
		name   string
		format string
		level  string
	}{
		{name: "format", format: "xml", level: "info"},
		{name: "level", format: "text", level: "verbose"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := newLogger(&bytes.Buffer{}, tt.format, tt.level); err == nil {
				t.Fatalf("newLogger(%q, %q) returned nil error", tt.format, tt.level)
			}
		})
	}
}

func TestParseLogFlagsRejectsInvalidOptions(t *testing.T) {
	for _, args := range [][]string{
		{"--log-format", "xml"},
		{"--log-level", "verbose"},
		{"unexpected"},
		{"--unknown"},
	} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			var stderr bytes.Buffer
			if _, _, err := parseLogFlags(args, &stderr); err == nil {
				t.Fatalf("parseLogFlags(%q) returned nil error", args)
			}
		})
	}
}

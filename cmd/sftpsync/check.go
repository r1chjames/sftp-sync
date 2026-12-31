package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"

	"github.com/r1chjames/sftp-sync/internal/config"
	"github.com/r1chjames/sftp-sync/internal/humanize"
	"github.com/r1chjames/sftp-sync/internal/syncer"
)

func parseCheckArgs(command, usage string, args []string, stderr io.Writer) (string, bool, int, bool) {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var asJSON bool
	fs.BoolVar(&asJSON, "json", false, "emit JSON")

	// Parse again on the remainder so flags work before or after the path.
	var positional []string
	rest := args
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprint(stderr, usageText)
				return "", false, exitOK, false
			}
			fmt.Fprintf(stderr, "%s: %v\n", command, err)
			usageError(stderr, usage)
			return "", false, exitUsage, false
		}
		rest = fs.Args()
		if len(rest) == 0 {
			break
		}
		positional = append(positional, rest[0])
		rest = rest[1:]
	}

	if len(positional) == 0 {
		usageError(stderr, usage)
		return "", false, exitUsage, false
	}
	if len(positional) > 1 {
		fmt.Fprintf(stderr, "%s: unexpected argument: %s\n", command, positional[1])
		usageError(stderr, usage)
		return "", false, exitUsage, false
	}
	return positional[0], asJSON, exitOK, true
}

func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

type validateOutput struct {
	Valid      bool     `json:"valid"`
	ConfigPath string   `json:"config_path"`
	Name       string   `json:"name"`
	Warnings   []string `json:"warnings"`
	Error      string   `json:"error"`
}

func runValidate(args []string, stdout, stderr io.Writer) int {
	path, asJSON, code, ok := parseCheckArgs("validate", "validate [--json] <config-file>", args, stderr)
	if !ok {
		return code
	}

	out := validateOutput{
		ConfigPath: path,
		Warnings:   []string{},
	}

	cfg, err := config.Load(path)
	if err != nil {
		out.Error = err.Error()
		if asJSON {
			writeJSON(stdout, out)
		} else {
			fmt.Fprintf(stderr, "invalid config: %v\n", err)
		}
		return exitFailure
	}

	out.Valid = true
	out.Name = cfg.Name
	out.Warnings = validateWarnings(path, cfg)
	if asJSON {
		writeJSON(stdout, out)
		return exitOK
	}

	fmt.Fprintf(stdout, "config valid: %s\n", path)
	if out.Name != "" {
		fmt.Fprintf(stdout, "name: %s\n", out.Name)
	}
	for _, warning := range out.Warnings {
		fmt.Fprintf(stdout, "warning: %s\n", warning)
	}
	return exitOK
}

func validateWarnings(path string, cfg *config.Config) []string {
	warnings := []string{}
	if cfg.SFTP.Password != "" {
		warnings = append(warnings, "sftp.password is set literally in the config file; prefer key_path or ssh-agent")
	}
	if info, err := os.Stat(path); err == nil && info.Mode().Perm()&^0o600 != 0 {
		warnings = append(warnings, fmt.Sprintf("config file %s has permissions %04o; run chmod 600", path, info.Mode().Perm()))
	}
	return warnings
}

var dryRunForCLI = func(ctx context.Context, cfg *config.Config) syncer.DryRunResult {
	return syncer.NewDryRunner().DryRun(ctx, cfg)
}

type testOutput struct {
	OK                  bool                `json:"ok"`
	Valid               bool                `json:"valid"`
	ConfigPath          string              `json:"config_path"`
	Name                string              `json:"name"`
	Connected           bool                `json:"connected"`
	RemoteFiles         int                 `json:"remote_files"`
	EligibleFiles       int                 `json:"eligible_files"`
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

func runTest(args []string, stdout, stderr io.Writer) int {
	path, asJSON, code, ok := parseCheckArgs("test", "test [--json] <config-file>", args, stderr)
	if !ok {
		return code
	}

	rep := testOutput{
		ConfigPath: path,
		Sample:     []syncer.DryRunFile{},
		Warnings:   []string{},
	}

	cfg, err := config.Load(path)
	if err != nil {
		rep.Error = err.Error()
		if asJSON {
			writeJSON(stdout, rep)
		} else {
			fmt.Fprintf(stderr, "invalid config: %v\n", err)
		}
		return exitFailure
	}

	rep.Valid = true
	rep.Name = cfg.Name
	result := dryRunForCLI(context.Background(), cfg)
	rep.Connected = result.Connected
	rep.RemoteFiles = result.RemoteFiles
	rep.EligibleFiles = result.EligibleFiles
	rep.EligibleBytes = result.EligibleBytes
	rep.Sample = result.Sample
	rep.DestinationPath = result.DestinationPath
	rep.DestinationWritable = result.DestinationWritable
	rep.FreeBytes = result.FreeBytes
	rep.FreeSpaceKnown = result.FreeSpaceKnown
	rep.FreeSpaceSufficient = result.FreeSpaceSufficient
	rep.Warnings = result.Warnings
	rep.Error = result.Error
	rep.OK = result.OK()
	if rep.Sample == nil {
		rep.Sample = []syncer.DryRunFile{}
	}
	if rep.Warnings == nil {
		rep.Warnings = []string{}
	}

	if asJSON {
		writeJSON(stdout, rep)
		if rep.OK {
			return exitOK
		}
		return exitFailure
	}
	if !rep.OK {
		fmt.Fprintf(stderr, "test failed: %s\n", rep.Error)
		for _, warning := range rep.Warnings {
			fmt.Fprintf(stderr, "warning: %s\n", warning)
		}
		return exitFailure
	}

	fmt.Fprintf(stdout, "config valid: %s\n", path)
	if rep.Name != "" {
		fmt.Fprintf(stdout, "name: %s\n", rep.Name)
	}
	fmt.Fprintln(stdout, "connected: yes")
	fmt.Fprintf(stdout, "remote files: %d (eligible: %d, bytes: %s)\n",
		rep.RemoteFiles, rep.EligibleFiles, humanize.Bytes(rep.EligibleBytes))
	fmt.Fprintf(stdout, "destination: %s (writable)\n", rep.DestinationPath)
	if rep.FreeSpaceKnown {
		status := "insufficient"
		if rep.FreeSpaceSufficient {
			status = "sufficient"
		}
		fmt.Fprintf(stdout, "free space: %s (%s)\n", formatFree(rep.FreeBytes), status)
	} else {
		fmt.Fprintln(stdout, "free space: unknown")
	}
	if len(rep.Sample) > 0 {
		fmt.Fprintf(stdout, "sample (up to 10 of %d eligible):\n", rep.EligibleFiles)
		for _, file := range rep.Sample {
			fmt.Fprintf(stdout, "  %s  %s\n", humanize.Bytes(file.Size), file.Path)
		}
	}
	for _, warning := range rep.Warnings {
		fmt.Fprintf(stdout, "warning: %s\n", warning)
	}
	return exitOK
}

func formatFree(n uint64) string {
	if n > math.MaxInt64 {
		return humanize.Bytes(math.MaxInt64)
	}
	return humanize.Bytes(int64(n))
}

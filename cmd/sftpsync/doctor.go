package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/r1chjames/sftp-sync/internal/doctor"
)

// doctorEnvForCLI is replaced in tests so doctor never probes the real machine.
var doctorEnvForCLI = func() doctor.Env {
	return doctor.DefaultEnv(version)
}

func runDoctor(args []string, stdout, stderr io.Writer, c jobClient) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var asJSON bool
	fs.BoolVar(&asJSON, "json", false, "emit JSON")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stderr, usageText)
			return exitOK
		}
		fmt.Fprintf(stderr, "doctor: %v\n", err)
		return usageError(stderr, "doctor [--json]")
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "doctor: unexpected argument: %s\n", fs.Arg(0))
		return usageError(stderr, "doctor [--json]")
	}

	env := doctorEnvForCLI()
	if env.Version == "" {
		env.Version = version
	}
	if c != nil {
		env.Client = c
	}
	report := doctor.RunChecks(env)
	if asJSON {
		writeJSON(stdout, report)
	} else {
		printDoctorReport(stdout, report)
	}
	if !report.OK {
		return exitFailure
	}
	return exitOK
}

func printDoctorReport(w io.Writer, r doctor.Report) {
	fmt.Fprintf(w, "sftpsync doctor (version %s)\n", r.Version)
	okCount, warnCount, failCount := 0, 0, 0
	for _, check := range r.Checks {
		fmt.Fprintf(w, "[%s] %s: %s\n",
			strings.ToUpper(check.Status), check.Name, check.Detail)
		if check.Fix != "" {
			fmt.Fprintf(w, "     fix: %s\n", check.Fix)
		}
		switch check.Status {
		case doctor.StatusOK:
			okCount++
		case doctor.StatusWarn:
			warnCount++
		case doctor.StatusFail:
			failCount++
		}
	}
	fmt.Fprintf(w, "%d checks: %d ok, %d warnings, %d failures\n",
		len(r.Checks), okCount, warnCount, failCount)
}

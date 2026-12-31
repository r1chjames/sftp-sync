package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/r1chjames/sftp-sync/internal/config"
	"github.com/r1chjames/sftp-sync/internal/daemon"
	"github.com/r1chjames/sftp-sync/internal/logfile"
	"github.com/r1chjames/sftp-sync/internal/syncer"
)

const doctorLowDiskBytes uint64 = 1 << 30

const (
	doctorStatusOK   = "ok"
	doctorStatusWarn = "warn"
	doctorStatusFail = "fail"
)

type doctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

type doctorReport struct {
	OK      bool          `json:"ok"`
	Version string        `json:"version"`
	Checks  []doctorCheck `json:"checks"`
}

type doctorEnv struct {
	Version        string
	SocketPath     string
	RegistryPath   string
	LogPath        string
	KnownHostsPath string
	SSHAuthSock    string
	Client         jobClient
	FreeBytes      func(string) (uint64, bool)
}

func defaultDoctorEnv() doctorEnv {
	return doctorEnv{
		Version:        version,
		SocketPath:     daemon.SocketPath(),
		RegistryPath:   config.ExpandHome("~/.local/share/sftpsync/registry.json"),
		LogPath:        logfile.DefaultPath(),
		KnownHostsPath: config.ExpandHome("~/.ssh/known_hosts"),
		SSHAuthSock:    os.Getenv("SSH_AUTH_SOCK"),
		Client:         nil,
		FreeBytes:      syncer.AvailableBytes,
	}
}

// doctorEnvForCLI is replaced in tests so doctor never probes the real machine.
var doctorEnvForCLI = defaultDoctorEnv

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
	report := runDoctorChecks(env)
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

func runDoctorChecks(env doctorEnv) doctorReport {
	report := doctorReport{
		Version: env.Version,
		Checks:  []doctorCheck{},
	}
	add := func(name, status, detail, fix string) {
		report.Checks = append(report.Checks, doctorCheck{
			Name: name, Status: status, Detail: detail, Fix: fix,
		})
	}

	// 1. version
	if env.Version == "" || env.Version == "dev" {
		add("version", doctorStatusWarn,
			fmt.Sprintf("version is %q; development builds cannot be upgraded", env.Version),
			"install a released version (sftpsync upgrade)")
	} else {
		add("version", doctorStatusOK, "sftpsync version "+env.Version, "")
	}

	// 2. daemon
	if env.Client == nil {
		add("daemon", doctorStatusFail, "no API client configured", "start sftpsyncd and retry")
	} else {
		jobs, err := env.Client.ListJobs()
		if err != nil {
			add("daemon", doctorStatusFail, "cannot reach daemon: "+failureMessage(err),
				fmt.Sprintf("start sftpsyncd and retry (socket %s)", env.SocketPath))
		} else {
			add("daemon", doctorStatusOK, fmt.Sprintf("daemon reachable (%d job(s))", len(jobs)), "")
		}
	}

	// 3. socket
	info, err := os.Stat(env.SocketPath)
	switch {
	case os.IsNotExist(err):
		add("socket", doctorStatusFail,
			fmt.Sprintf("socket not found at %s", env.SocketPath),
			fmt.Sprintf("start sftpsyncd to create %s", env.SocketPath))
	case err != nil:
		add("socket", doctorStatusFail,
			fmt.Sprintf("cannot stat %s: %v", env.SocketPath, err), "")
	case info.Mode()&os.ModeSocket == 0:
		add("socket", doctorStatusFail,
			fmt.Sprintf("%s is not a Unix socket", env.SocketPath),
			fmt.Sprintf("remove stale %s and restart sftpsyncd", env.SocketPath))
	case info.Mode().Perm() != 0o600:
		add("socket", doctorStatusFail,
			fmt.Sprintf("permissions %04o on %s", info.Mode().Perm(), env.SocketPath),
			fmt.Sprintf("chmod 600 %s", env.SocketPath))
	default:
		add("socket", doctorStatusOK,
			fmt.Sprintf("socket ready at %s", env.SocketPath), "")
	}

	// 4. registry
	type registryEntry struct {
		ID         string `json:"id"`
		ConfigPath string `json:"config_path"`
	}
	var entries []registryEntry
	readable := false
	data, err := os.ReadFile(env.RegistryPath)
	switch {
	case os.IsNotExist(err):
		readable = true
		add("registry", doctorStatusOK,
			fmt.Sprintf("no jobs registered yet (no registry at %s)", env.RegistryPath), "")
	case err != nil:
		add("registry", doctorStatusFail,
			fmt.Sprintf("cannot read registry %s: %v", env.RegistryPath, err),
			fmt.Sprintf("back up and remove %s, then re-add jobs", env.RegistryPath))
	default:
		var reg struct {
			Jobs []registryEntry `json:"jobs"`
		}
		if err := json.Unmarshal(data, &reg); err != nil {
			add("registry", doctorStatusFail,
				fmt.Sprintf("cannot parse registry %s: %v", env.RegistryPath, err),
				fmt.Sprintf("back up and remove %s, then re-add jobs", env.RegistryPath))
		} else {
			readable = true
			entries = reg.Jobs
			add("registry", doctorStatusOK,
				fmt.Sprintf("%d job(s) registered", len(entries)), "")
		}
	}

	// 5. job_configs
	var loaded []*config.Config
	if !readable {
		add("job_configs", doctorStatusWarn, "skipped: registry could not be read", "")
	} else if len(entries) == 0 {
		add("job_configs", doctorStatusOK, "no jobs to check", "")
	} else {
		var failures, warnings []string
		for _, entry := range entries {
			cfg, err := config.Load(entry.ConfigPath)
			if err != nil {
				failures = append(failures,
					fmt.Sprintf("job %s (%s): %v", entry.ID, entry.ConfigPath, err))
				continue
			}
			loaded = append(loaded, cfg)
			if w := cfg.Warnings(); len(w) > 0 {
				warnings = append(warnings,
					fmt.Sprintf("job %s: %s", entry.ID, strings.Join(w, "; ")))
			}
		}
		switch {
		case len(failures) > 0:
			add("job_configs", doctorStatusFail, strings.Join(failures, "; "),
				"fix the listed config files or run `sftpsync remove <id>`")
		case len(warnings) > 0:
			add("job_configs", doctorStatusWarn, strings.Join(warnings, "; "),
				"address config warnings (chmod 600 or use secret references)")
		default:
			add("job_configs", doctorStatusOK,
				fmt.Sprintf("%d job config(s) valid", len(entries)), "")
		}
	}

	// 6. ssh_agent
	switch {
	case env.SSHAuthSock == "":
		add("ssh_agent", doctorStatusWarn, "SSH_AUTH_SOCK is not set",
			"run eval $(ssh-agent) and ssh-add if using agent auth; key or password auth still works")
	default:
		info, err := os.Stat(env.SSHAuthSock)
		if err != nil {
			add("ssh_agent", doctorStatusWarn,
				fmt.Sprintf("SSH_AUTH_SOCK %s is stale: %v", env.SSHAuthSock, err),
				"start ssh-agent or unset SSH_AUTH_SOCK")
		} else if info.Mode()&os.ModeSocket == 0 {
			add("ssh_agent", doctorStatusWarn,
				fmt.Sprintf("SSH_AUTH_SOCK %s is not a socket", env.SSHAuthSock),
				"start ssh-agent or unset SSH_AUTH_SOCK")
		} else {
			add("ssh_agent", doctorStatusOK,
				fmt.Sprintf("SSH agent reachable at %s", env.SSHAuthSock), "")
		}
	}

	// 7. known_hosts
	info, err = os.Stat(env.KnownHostsPath)
	switch {
	case os.IsNotExist(err):
		add("known_hosts", doctorStatusWarn,
			fmt.Sprintf("no known_hosts file at %s", env.KnownHostsPath),
			"add host keys with `ssh-keyscan -H <host> >> ~/.ssh/known_hosts`")
	case err != nil:
		add("known_hosts", doctorStatusFail,
			fmt.Sprintf("cannot stat %s: %v", env.KnownHostsPath, err), "")
	case info.IsDir():
		add("known_hosts", doctorStatusFail,
			fmt.Sprintf("%s is a directory", env.KnownHostsPath),
			fmt.Sprintf("check permissions on %s", env.KnownHostsPath))
	default:
		f, err := os.Open(env.KnownHostsPath)
		if err != nil {
			add("known_hosts", doctorStatusFail,
				fmt.Sprintf("cannot open %s: %v", env.KnownHostsPath, err),
				fmt.Sprintf("check permissions on %s", env.KnownHostsPath))
		} else if err := f.Close(); err != nil {
			add("known_hosts", doctorStatusFail,
				fmt.Sprintf("cannot close %s: %v", env.KnownHostsPath, err),
				fmt.Sprintf("check permissions on %s", env.KnownHostsPath))
		} else {
			add("known_hosts", doctorStatusOK,
				fmt.Sprintf("known_hosts readable at %s", env.KnownHostsPath), "")
		}
	}

	// 8. log_file
	info, err = os.Stat(env.LogPath)
	switch {
	case os.IsNotExist(err):
		add("log_file", doctorStatusOK,
			fmt.Sprintf("log file not found yet at %s", env.LogPath), "")
	case err != nil:
		add("log_file", doctorStatusWarn,
			fmt.Sprintf("cannot stat %s: %v", env.LogPath, err), "")
	case info.Size() > logfile.DefaultMaxBytes:
		add("log_file", doctorStatusWarn,
			fmt.Sprintf("log is %s, over the %s limit",
				formatFree(uint64(info.Size())), formatFree(uint64(logfile.DefaultMaxBytes))),
			fmt.Sprintf("restart sftpsyncd to rotate the log or remove %s", env.LogPath))
	default:
		add("log_file", doctorStatusOK,
			fmt.Sprintf("log file at %s is %s", env.LogPath, formatFree(uint64(info.Size()))), "")
	}

	// 9. disk_space
	if len(loaded) == 0 {
		add("disk_space", doctorStatusOK, "no job destinations to check", "")
	} else {
		var details, problems []string
		for _, cfg := range loaded {
			if env.FreeBytes == nil {
				problems = append(problems,
					fmt.Sprintf("%s: free space unknown", cfg.LocalPath))
				details = append(details, problems[len(problems)-1])
				continue
			}
			available, known := env.FreeBytes(cfg.LocalPath)
			if !known {
				problems = append(problems,
					fmt.Sprintf("%s: free space unknown", cfg.LocalPath))
				details = append(details, problems[len(problems)-1])
				continue
			}
			if available < doctorLowDiskBytes {
				problems = append(problems, fmt.Sprintf("%s: only %s free",
					cfg.LocalPath, formatFree(available)))
				details = append(details, problems[len(problems)-1])
				continue
			}
			details = append(details, fmt.Sprintf("%s: %s free",
				cfg.LocalPath, formatFree(available)))
		}
		if len(problems) > 0 {
			add("disk_space", doctorStatusWarn, strings.Join(details, "; "),
				"ensure each local_path exists and its volume has at least 1 GiB free")
		} else {
			add("disk_space", doctorStatusOK, strings.Join(details, "; "), "")
		}
	}

	report.OK = true
	for _, check := range report.Checks {
		if check.Status == doctorStatusFail {
			report.OK = false
		}
	}
	return report
}

func printDoctorReport(w io.Writer, r doctorReport) {
	fmt.Fprintf(w, "sftpsync doctor (version %s)\n", r.Version)
	okCount, warnCount, failCount := 0, 0, 0
	for _, check := range r.Checks {
		fmt.Fprintf(w, "[%s] %s: %s\n",
			strings.ToUpper(check.Status), check.Name, check.Detail)
		if check.Fix != "" {
			fmt.Fprintf(w, "     fix: %s\n", check.Fix)
		}
		switch check.Status {
		case doctorStatusOK:
			okCount++
		case doctorStatusWarn:
			warnCount++
		case doctorStatusFail:
			failCount++
		}
	}
	fmt.Fprintf(w, "%d checks: %d ok, %d warnings, %d failures\n",
		len(r.Checks), okCount, warnCount, failCount)
}

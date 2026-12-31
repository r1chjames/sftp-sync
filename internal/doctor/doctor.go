package doctor

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"

	"github.com/r1chjames/sftp-sync/internal/apiclient"
	"github.com/r1chjames/sftp-sync/internal/config"
	"github.com/r1chjames/sftp-sync/internal/daemon"
	"github.com/r1chjames/sftp-sync/internal/humanize"
	"github.com/r1chjames/sftp-sync/internal/logfile"
	"github.com/r1chjames/sftp-sync/internal/syncer"
)

// LowDiskBytes is the free-space threshold below which the disk_space check
// warns.
const LowDiskBytes uint64 = 1 << 30

const (
	StatusOK   = "ok"
	StatusWarn = "warn"
	StatusFail = "fail"
)

// Check is one diagnostic result.
type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

// Report is the full output of the doctor checks.
type Report struct {
	OK      bool    `json:"ok"`
	Version string  `json:"version"`
	Checks  []Check `json:"checks"`
}

// JobLister is the part of the daemon API the daemon check needs.
type JobLister interface {
	ListJobs() ([]daemon.JobResponse, error)
}

// Env describes everything RunChecks reads, so tests can exercise the checks
// without touching the real machine.
type Env struct {
	Version        string
	SocketPath     string
	RegistryPath   string
	LogPath        string
	KnownHostsPath string
	SSHAuthSock    string
	Client         JobLister
	FreeBytes      func(string) (uint64, bool)
}

// DefaultEnv returns the real machine's environment for the given version.
func DefaultEnv(version string) Env {
	return Env{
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

// failureMessage adds context for a daemon that is not running.
func failureMessage(err error) string {
	var unreachable *apiclient.UnreachableError
	if errors.As(err, &unreachable) {
		return fmt.Sprintf("cannot reach daemon (is it running?): %v", err)
	}
	return err.Error()
}

// RunChecks runs the nine read-only health checks in a fixed order.
func RunChecks(env Env) Report {
	report := Report{
		Version: env.Version,
		Checks:  []Check{},
	}
	add := func(name, status, detail, fix string) {
		report.Checks = append(report.Checks, Check{
			Name: name, Status: status, Detail: detail, Fix: fix,
		})
	}

	// 1. version
	if env.Version == "" || env.Version == "dev" {
		add("version", StatusWarn,
			fmt.Sprintf("version is %q; development builds cannot be upgraded", env.Version),
			"install a released version (sftpsync upgrade)")
	} else {
		add("version", StatusOK, "sftpsync version "+env.Version, "")
	}

	// 2. daemon
	if env.Client == nil {
		add("daemon", StatusFail, "no API client configured", "start sftpsyncd and retry")
	} else {
		jobs, err := env.Client.ListJobs()
		if err != nil {
			add("daemon", StatusFail, "cannot reach daemon: "+failureMessage(err),
				fmt.Sprintf("start sftpsyncd and retry (socket %s)", env.SocketPath))
		} else {
			add("daemon", StatusOK, fmt.Sprintf("daemon reachable (%d job(s))", len(jobs)), "")
		}
	}

	// 3. socket
	info, err := os.Stat(env.SocketPath)
	switch {
	case os.IsNotExist(err):
		add("socket", StatusFail,
			fmt.Sprintf("socket not found at %s", env.SocketPath),
			fmt.Sprintf("start sftpsyncd to create %s", env.SocketPath))
	case err != nil:
		add("socket", StatusFail,
			fmt.Sprintf("cannot stat %s: %v", env.SocketPath, err), "")
	case info.Mode()&os.ModeSocket == 0:
		add("socket", StatusFail,
			fmt.Sprintf("%s is not a Unix socket", env.SocketPath),
			fmt.Sprintf("remove stale %s and restart sftpsyncd", env.SocketPath))
	case info.Mode().Perm() != 0o600:
		add("socket", StatusFail,
			fmt.Sprintf("permissions %04o on %s", info.Mode().Perm(), env.SocketPath),
			fmt.Sprintf("chmod 600 %s", env.SocketPath))
	default:
		add("socket", StatusOK,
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
		add("registry", StatusOK,
			fmt.Sprintf("no jobs registered yet (no registry at %s)", env.RegistryPath), "")
	case err != nil:
		add("registry", StatusFail,
			fmt.Sprintf("cannot read registry %s: %v", env.RegistryPath, err),
			fmt.Sprintf("back up and remove %s, then re-add jobs", env.RegistryPath))
	default:
		var reg struct {
			Jobs []registryEntry `json:"jobs"`
		}
		if err := json.Unmarshal(data, &reg); err != nil {
			add("registry", StatusFail,
				fmt.Sprintf("cannot parse registry %s: %v", env.RegistryPath, err),
				fmt.Sprintf("back up and remove %s, then re-add jobs", env.RegistryPath))
		} else {
			readable = true
			entries = reg.Jobs
			add("registry", StatusOK,
				fmt.Sprintf("%d job(s) registered", len(entries)), "")
		}
	}

	// 5. job_configs
	var loaded []*config.Config
	if !readable {
		add("job_configs", StatusWarn, "skipped: registry could not be read", "")
	} else if len(entries) == 0 {
		add("job_configs", StatusOK, "no jobs to check", "")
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
			add("job_configs", StatusFail, strings.Join(failures, "; "),
				"fix the listed config files or run `sftpsync remove <id>`")
		case len(warnings) > 0:
			add("job_configs", StatusWarn, strings.Join(warnings, "; "),
				"address config warnings (chmod 600 or use secret references)")
		default:
			add("job_configs", StatusOK,
				fmt.Sprintf("%d job config(s) valid", len(entries)), "")
		}
	}

	// 6. ssh_agent
	switch {
	case env.SSHAuthSock == "":
		add("ssh_agent", StatusWarn, "SSH_AUTH_SOCK is not set",
			"run eval $(ssh-agent) and ssh-add if using agent auth; key or password auth still works")
	default:
		info, err := os.Stat(env.SSHAuthSock)
		if err != nil {
			add("ssh_agent", StatusWarn,
				fmt.Sprintf("SSH_AUTH_SOCK %s is stale: %v", env.SSHAuthSock, err),
				"start ssh-agent or unset SSH_AUTH_SOCK")
		} else if info.Mode()&os.ModeSocket == 0 {
			add("ssh_agent", StatusWarn,
				fmt.Sprintf("SSH_AUTH_SOCK %s is not a socket", env.SSHAuthSock),
				"start ssh-agent or unset SSH_AUTH_SOCK")
		} else {
			add("ssh_agent", StatusOK,
				fmt.Sprintf("SSH agent reachable at %s", env.SSHAuthSock), "")
		}
	}

	// 7. known_hosts
	info, err = os.Stat(env.KnownHostsPath)
	switch {
	case os.IsNotExist(err):
		add("known_hosts", StatusWarn,
			fmt.Sprintf("no known_hosts file at %s", env.KnownHostsPath),
			"add host keys with `ssh-keyscan -H <host> >> ~/.ssh/known_hosts`")
	case err != nil:
		add("known_hosts", StatusFail,
			fmt.Sprintf("cannot stat %s: %v", env.KnownHostsPath, err), "")
	case info.IsDir():
		add("known_hosts", StatusFail,
			fmt.Sprintf("%s is a directory", env.KnownHostsPath),
			fmt.Sprintf("check permissions on %s", env.KnownHostsPath))
	default:
		f, err := os.Open(env.KnownHostsPath)
		if err != nil {
			add("known_hosts", StatusFail,
				fmt.Sprintf("cannot open %s: %v", env.KnownHostsPath, err),
				fmt.Sprintf("check permissions on %s", env.KnownHostsPath))
		} else if err := f.Close(); err != nil {
			add("known_hosts", StatusFail,
				fmt.Sprintf("cannot close %s: %v", env.KnownHostsPath, err),
				fmt.Sprintf("check permissions on %s", env.KnownHostsPath))
		} else {
			add("known_hosts", StatusOK,
				fmt.Sprintf("known_hosts readable at %s", env.KnownHostsPath), "")
		}
	}

	// 8. log_file
	info, err = os.Stat(env.LogPath)
	switch {
	case os.IsNotExist(err):
		add("log_file", StatusOK,
			fmt.Sprintf("log file not found yet at %s", env.LogPath), "")
	case err != nil:
		add("log_file", StatusWarn,
			fmt.Sprintf("cannot stat %s: %v", env.LogPath, err), "")
	case info.Size() > logfile.DefaultMaxBytes:
		add("log_file", StatusWarn,
			fmt.Sprintf("log is %s, over the %s limit",
				formatFree(uint64(info.Size())), formatFree(uint64(logfile.DefaultMaxBytes))),
			fmt.Sprintf("restart sftpsyncd to rotate the log or remove %s", env.LogPath))
	default:
		add("log_file", StatusOK,
			fmt.Sprintf("log file at %s is %s", env.LogPath, formatFree(uint64(info.Size()))), "")
	}

	// 9. disk_space
	if len(loaded) == 0 {
		add("disk_space", StatusOK, "no job destinations to check", "")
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
			if available < LowDiskBytes {
				problems = append(problems, fmt.Sprintf("%s: only %s free",
					cfg.LocalPath, formatFree(available)))
				details = append(details, problems[len(problems)-1])
				continue
			}
			details = append(details, fmt.Sprintf("%s: %s free",
				cfg.LocalPath, formatFree(available)))
		}
		if len(problems) > 0 {
			add("disk_space", StatusWarn, strings.Join(details, "; "),
				"ensure each local_path exists and its volume has at least 1 GiB free")
		} else {
			add("disk_space", StatusOK, strings.Join(details, "; "), "")
		}
	}

	report.OK = true
	for _, check := range report.Checks {
		if check.Status == StatusFail {
			report.OK = false
		}
	}
	return report
}

func formatFree(n uint64) string {
	if n > math.MaxInt64 {
		return humanize.Bytes(math.MaxInt64)
	}
	return humanize.Bytes(int64(n))
}

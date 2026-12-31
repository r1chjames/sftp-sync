package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/r1chjames/sftp-sync/internal/apiclient"
	"github.com/r1chjames/sftp-sync/internal/daemon"
	"github.com/r1chjames/sftp-sync/internal/humanize"
	"github.com/r1chjames/sftp-sync/internal/logfile"
	"github.com/r1chjames/sftp-sync/internal/selfmanage"
	"github.com/r1chjames/sftp-sync/internal/state"
)

// Exit codes. Usage errors are separated from request failures so scripts can
// tell "you called it wrong" from "the daemon said no".
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

// jobClient is the slice of the API client the CLI uses, so command dispatch
// can be tested without a daemon.
type jobClient interface {
	AddJob(configPath string) (daemon.JobResponse, error)
	ListJobs() ([]daemon.JobResponse, error)
	RemoveJob(id string) error
	SyncJob(id string) (daemon.JobResponse, error)
	PauseJob(id string) (daemon.JobResponse, error)
	ResumeJob(id string) (daemon.JobResponse, error)
	ReloadJob(id string) (daemon.JobResponse, error)
	JobHistory(id, outcome string, limit int, cursor string) (state.HistoryPage, error)
	Shutdown() error
}

// version is stamped at release time via -X main.version.
var version = "dev"

// selfmanageEnvForCLI is replaced in tests so lifecycle commands never touch
// the real machine.
var selfmanageEnvForCLI = selfmanage.DefaultEnv

// logPathForCLI is replaced in tests so the logs command reads a temp file.
var logPathForCLI = logfile.DefaultPath

const usageText = `usage: sftpsync <command> [args]

commands:
  add <config-file>   submit a new sync job
  init                create a job config interactively and test it
  validate [--json] <config-file>
                      check a config file without contacting the daemon
  test [--json] <config-file>
                      validate config, connect and dry-run scan a remote
  list [--json]       list all jobs
  status [<id>] [--json]
                      show job status (all jobs if no id given)
  sync <id>           scan and download now
  pause <id>          stop starting new scans and downloads
  resume <id>         clear the paused state and scan immediately
  reload <id>         reload the job config in place
  remove <id>         stop and remove a job
  stop                shut down the daemon
  doctor [--json]     check daemon, socket, config and environment health
  upgrade [--version <tag>] [--check]
                      upgrade sftpsync and sftpsyncd from GitHub releases
  uninstall [--purge] [--yes]
                      remove sftpsync and its service (--purge deletes data)
  logs [<id>] [-f] [--lines N]
                      show daemon log entries, optionally for one job
  ui [--port <p>] [--no-open]
                      serve the local Web UI on 127.0.0.1
  history [<id>] [--outcome <o>] [--limit N] [--json]
                      show recent transfer outcomes (all jobs if no id given)
  version [--json]    print the client version

exit codes:
  0 success, 1 request failed, 2 invalid command line
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, apiclient.New()))
}

// run dispatches a command line and returns the process exit code. It is
// separate from main so argument validation and output can be tested without
// calling os.Exit.
func run(args []string, stdout, stderr io.Writer, c jobClient) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usageText)
		return exitUsage
	}

	command := args[0]
	hasArg := len(args) > 1

	switch command {
	case "version", "--version", "-version", "-v":
		return runVersion(args[1:], stdout, stderr)

	case "add":
		if !hasArg {
			return usageError(stderr, "add <config-file>")
		}
		abs, err := filepath.Abs(args[1])
		if err != nil {
			return failedf(stderr, "resolve path: %v", err)
		}
		job, err := c.AddJob(abs)
		if err != nil {
			return failedf(stderr, "%s", failureMessage(err))
		}
		fmt.Fprintf(stdout, "added job %s\n", job.ID)
		return exitOK

	case "init":
		return runInit(args[1:], stdout, stderr, c)

	case "validate":
		return runValidate(args[1:], stdout, stderr)

	case "test":
		return runTest(args[1:], stdout, stderr)

	case "list", "ls":
		return runList(args[1:], stdout, stderr, c)

	case "status":
		return runStatus(c, args[1:], stdout, stderr)

	case "doctor":
		return runDoctor(args[1:], stdout, stderr, c)

	case "logs":
		return runLogs(args[1:], stdout, stderr)

	case "ui":
		return runUI(args[1:], stdout, stderr)

	case "history":
		return runHistory(c, args[1:], stdout, stderr)

	case "sync", "pause", "resume":
		if !hasArg {
			return usageError(stderr, command+" <id>")
		}
		job, err := controlJob(c, command, args[1])
		if err != nil {
			return failedf(stderr, "%s", failureMessage(err))
		}
		fmt.Fprintf(stdout, "%s requested for job %s\n", command, job.ID)
		return exitOK

	case "reload":
		if !hasArg {
			return usageError(stderr, "reload <id>")
		}
		job, err := c.ReloadJob(args[1])
		if err != nil {
			return failedf(stderr, "%s", failureMessage(err))
		}
		fmt.Fprintf(stdout, "reloaded job %s\n", job.ID)
		return exitOK

	case "remove", "rm":
		if !hasArg {
			return usageError(stderr, "remove <id>")
		}
		if err := c.RemoveJob(args[1]); err != nil {
			return failedf(stderr, "%s", failureMessage(err))
		}
		fmt.Fprintf(stdout, "removed job %s\n", args[1])
		return exitOK

	case "stop":
		if err := c.Shutdown(); err != nil {
			return failedf(stderr, "%s", failureMessage(err))
		}
		fmt.Fprintln(stdout, "daemon shutting down")
		return exitOK

	case "upgrade":
		return runUpgrade(args[1:], stdout, stderr)

	case "uninstall":
		return runUninstall(args[1:], stdout, stderr, c)

	default:
		fmt.Fprintf(stderr, "unknown command: %s\n", command)
		fmt.Fprint(stderr, usageText)
		return exitUsage
	}
}

func runVersion(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var asJSON bool
	fs.BoolVar(&asJSON, "json", false, "emit JSON")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stderr, usageText)
			return exitOK
		}
		fmt.Fprintf(stderr, "version: %v\n", err)
		return usageError(stderr, "version [--json]")
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "version: unexpected argument: %s\n", fs.Arg(0))
		return usageError(stderr, "version [--json]")
	}

	if asJSON {
		writeJSON(stdout, struct {
			Version string `json:"version"`
		}{Version: version})
	} else {
		fmt.Fprintln(stdout, version)
	}
	return exitOK
}

func runList(args []string, stdout, stderr io.Writer, c jobClient) int {
	const usage = "list [--json]"

	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var asJSON bool
	fs.BoolVar(&asJSON, "json", false, "emit JSON")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stderr, usageText)
			return exitOK
		}
		fmt.Fprintf(stderr, "list: %v\n", err)
		return usageError(stderr, usage)
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "list: unexpected argument: %s\n", fs.Arg(0))
		return usageError(stderr, usage)
	}

	jobs, err := c.ListJobs()
	if err != nil {
		return failedf(stderr, "%s", failureMessage(err))
	}
	if asJSON {
		if jobs == nil {
			jobs = []daemon.JobResponse{}
		}
		writeJSON(stdout, jobs)
		return exitOK
	}
	printJobList(stdout, jobs)
	return exitOK
}

func runUpgrade(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("upgrade", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var targetVersion string
	var check bool
	fs.StringVar(&targetVersion, "version", "", "release tag to install")
	fs.BoolVar(&check, "check", false, "report whether an update is available")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stderr, usageText)
			return exitOK
		}
		fmt.Fprintf(stderr, "upgrade: %v\n", err)
		return usageError(stderr, "upgrade [--version <tag>] [--check]")
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "upgrade: unexpected argument: %s\n", fs.Arg(0))
		return usageError(stderr, "upgrade [--version <tag>] [--check]")
	}

	env := selfmanageEnvForCLI()
	env.Version = version
	env.Stdout = stdout
	env.Stderr = stderr
	if err := selfmanage.Upgrade(env, selfmanage.UpgradeOptions{
		Version: targetVersion,
		Check:   check,
	}); err != nil {
		return failedf(stderr, "%s", err)
	}
	return exitOK
}

func runUninstall(args []string, stdout, stderr io.Writer, c jobClient) int {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var purge, yes bool
	fs.BoolVar(&purge, "purge", false, "also remove data and config directories")
	fs.BoolVar(&yes, "yes", false, "confirm --purge without prompting")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stderr, usageText)
			return exitOK
		}
		fmt.Fprintf(stderr, "uninstall: %v\n", err)
		return usageError(stderr, "uninstall [--purge] [--yes]")
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "uninstall: unexpected argument: %s\n", fs.Arg(0))
		return usageError(stderr, "uninstall [--purge] [--yes]")
	}

	env := selfmanageEnvForCLI()
	env.Version = version
	env.Stdout = stdout
	env.Stderr = stderr
	if c != nil {
		env.Shutdown = c.Shutdown
	}
	if err := selfmanage.Uninstall(env, selfmanage.UninstallOptions{
		Purge: purge,
		Yes:   yes,
	}); err != nil {
		if errors.Is(err, selfmanage.ErrUninstallCancelled) {
			return failedf(stderr, "uninstall cancelled; nothing was removed (pass --yes to skip the prompt)")
		}
		return failedf(stderr, "%s", err)
	}
	return exitOK
}

func runLogs(args []string, stdout, stderr io.Writer) int {
	const usage = "logs [<id>] [-f] [--lines N]"

	fs := flag.NewFlagSet("logs", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var follow bool
	var lines int
	fs.BoolVar(&follow, "f", false, "follow appended entries")
	fs.IntVar(&lines, "lines", 100, "number of entries to show")

	// The flag package stops at the first positional argument, so parse again
	// on the remainder to allow flags before or after the optional job id.
	var positional []string
	rest := args
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprint(stderr, usageText)
				return exitOK
			}
			fmt.Fprintf(stderr, "logs: %v\n", err)
			return usageError(stderr, usage)
		}
		rest = fs.Args()
		if len(rest) == 0 {
			break
		}
		positional = append(positional, rest[0])
		rest = rest[1:]
	}

	if len(positional) > 1 {
		fmt.Fprintf(stderr, "logs: unexpected argument: %s\n", positional[1])
		return usageError(stderr, usage)
	}
	if lines < 1 {
		fmt.Fprintln(stderr, "logs: --lines must be >= 1")
		return usageError(stderr, usage)
	}

	jobID := ""
	if len(positional) == 1 {
		jobID = positional[0]
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	path := logPathForCLI()
	err := logfile.Run(ctx, logfile.Options{Path: path, JobID: jobID, Lines: lines, Follow: follow, Out: stdout})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return failedf(stderr, "log file not found: %s (start the daemon to create it)", path)
		}
		return failedf(stderr, "logs: %v", err)
	}
	return exitOK
}

// historyRecord is one transfer outcome in a merged, cross-job history view.
type historyRecord struct {
	JobID   string    `json:"job_id"`
	JobName string    `json:"job_name,omitempty"`
	Time    time.Time `json:"time"`
	Path    string    `json:"path"`
	Outcome string    `json:"outcome"`
	Bytes   int64     `json:"bytes"`
	Detail  string    `json:"detail,omitempty"`
	Error   string    `json:"error,omitempty"`
}

func historyRecords(jobID, jobName string, entries []state.HistoryEntry) []historyRecord {
	records := make([]historyRecord, 0, len(entries))
	for _, e := range entries {
		records = append(records, historyRecord{
			JobID:   jobID,
			JobName: jobName,
			Time:    e.Time,
			Path:    e.Path,
			Outcome: e.Outcome,
			Bytes:   e.Bytes,
			Detail:  e.Detail,
			Error:   e.Error,
		})
	}
	return records
}

func runHistory(c jobClient, args []string, stdout, stderr io.Writer) int {
	const usage = "history [<id>] [--outcome <o>] [--limit N] [--json]"

	fs := flag.NewFlagSet("history", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var outcome string
	var limit int
	var asJSON bool
	fs.StringVar(&outcome, "outcome", "", "filter by outcome")
	fs.IntVar(&limit, "limit", 100, "maximum number of entries to show")
	fs.BoolVar(&asJSON, "json", false, "emit JSON")

	// The flag package stops at the first positional argument, so parse again
	// on the remainder to allow flags before or after the optional job id.
	var positional []string
	rest := args
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprint(stderr, usageText)
				return exitOK
			}
			fmt.Fprintf(stderr, "history: %v\n", err)
			return usageError(stderr, usage)
		}
		rest = fs.Args()
		if len(rest) == 0 {
			break
		}
		positional = append(positional, rest[0])
		rest = rest[1:]
	}

	if len(positional) > 1 {
		fmt.Fprintf(stderr, "history: unexpected argument: %s\n", positional[1])
		return usageError(stderr, usage)
	}
	if limit < 1 {
		fmt.Fprintln(stderr, "history: --limit must be >= 1")
		return usageError(stderr, usage)
	}
	if outcome != "" && !state.ValidOutcome(outcome) {
		fmt.Fprintf(stderr, "history: invalid outcome: %s (want imported, renamed, skipped, or failed)\n", outcome)
		return usageError(stderr, usage)
	}

	var records []historyRecord
	if len(positional) == 1 {
		id := positional[0]
		page, err := c.JobHistory(id, outcome, limit, "")
		if err != nil {
			return failedf(stderr, "%s", failureMessage(err))
		}
		records = historyRecords(id, "", page.Items)
	} else {
		jobs, err := c.ListJobs()
		if err != nil {
			return failedf(stderr, "%s", failureMessage(err))
		}
		if len(jobs) == 0 {
			if asJSON {
				writeJSON(stdout, []historyRecord{})
			} else {
				fmt.Fprintln(stdout, "no jobs")
			}
			return exitOK
		}
		records = []historyRecord{}
		for _, j := range jobs {
			page, err := c.JobHistory(j.ID, outcome, limit, "")
			if err != nil {
				return failedf(stderr, "%s", failureMessage(err))
			}
			records = append(records, historyRecords(j.ID, j.DisplayName(), page.Items)...)
		}
		sort.SliceStable(records, func(i, k int) bool {
			return records[i].Time.After(records[k].Time)
		})
		if len(records) > limit {
			records = records[:limit]
		}
	}

	if asJSON {
		if records == nil {
			records = []historyRecord{}
		}
		writeJSON(stdout, records)
		return exitOK
	}
	if len(records) == 0 {
		fmt.Fprintln(stdout, "no history")
		return exitOK
	}
	printHistory(stdout, records, len(positional) == 0)
	return exitOK
}

var cellReplacer = strings.NewReplacer("\t", " ", "\r", " ", "\n", " ")

func sanitizeCell(s string) string {
	return cellReplacer.Replace(s)
}

func printHistory(w io.Writer, records []historyRecord, showJob bool) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	header := "TIME\tJOB\tREMOTE FILE\tOUTCOME\tBYTES\tDETAIL"
	if !showJob {
		header = "TIME\tREMOTE FILE\tOUTCOME\tBYTES\tDETAIL"
	}
	fmt.Fprintln(tw, header)
	for _, r := range records {
		detail := r.Error
		if detail == "" {
			detail = r.Detail
		}
		if detail == "" {
			detail = "-"
		}
		cells := []string{formatTime(r.Time)}
		if showJob {
			label := r.JobID
			if r.JobName != "" && r.JobName != r.JobID {
				label = fmt.Sprintf("%s (%s)", r.JobName, r.JobID)
			}
			cells = append(cells, label)
		}
		cells = append(cells, r.Path, r.Outcome, humanize.Bytes(r.Bytes), detail)
		for i := range cells {
			cells[i] = sanitizeCell(cells[i])
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	tw.Flush()
}

func controlJob(c jobClient, action, id string) (daemon.JobResponse, error) {
	switch action {
	case "sync":
		return c.SyncJob(id)
	case "pause":
		return c.PauseJob(id)
	case "resume":
		return c.ResumeJob(id)
	}
	return daemon.JobResponse{}, fmt.Errorf("unsupported command: %s", action)
}

func runStatus(c jobClient, args []string, stdout, stderr io.Writer) int {
	const usage = "status [<id>] [--json]"

	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var asJSON bool
	fs.BoolVar(&asJSON, "json", false, "emit JSON")

	// The flag package stops at the first positional argument, so parse again
	// on the remainder to allow flags before or after the optional job id.
	var positional []string
	rest := args
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprint(stderr, usageText)
				return exitOK
			}
			fmt.Fprintf(stderr, "status: %v\n", err)
			return usageError(stderr, usage)
		}
		rest = fs.Args()
		if len(rest) == 0 {
			break
		}
		positional = append(positional, rest[0])
		rest = rest[1:]
	}

	if len(positional) > 1 {
		fmt.Fprintf(stderr, "status: unexpected argument: %s\n", positional[1])
		return usageError(stderr, usage)
	}

	jobs, err := c.ListJobs()
	if err != nil {
		return failedf(stderr, "%s", failureMessage(err))
	}

	if len(positional) == 1 {
		id := positional[0]
		for _, j := range jobs {
			if j.ID == id {
				if asJSON {
					writeJSON(stdout, j)
				} else {
					printJobDetail(stdout, j)
				}
				return exitOK
			}
		}
		return failedf(stderr, "job %s not found", id)
	}

	if asJSON {
		if jobs == nil {
			jobs = []daemon.JobResponse{}
		}
		writeJSON(stdout, jobs)
		return exitOK
	}
	if len(jobs) == 0 {
		fmt.Fprintln(stdout, "no jobs")
		return exitOK
	}
	for i, j := range jobs {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		printJobDetail(stdout, j)
	}
	return exitOK
}

func usageError(stderr io.Writer, usage string) int {
	fmt.Fprintf(stderr, "usage: sftpsync %s\n", usage)
	return exitUsage
}

func failedf(stderr io.Writer, format string, a ...any) int {
	fmt.Fprintf(stderr, format+"\n", a...)
	return exitFailure
}

// failureMessage adds context for the two common failure modes: a daemon that
// is not running, and a job that does not exist.
func failureMessage(err error) string {
	var unreachable *apiclient.UnreachableError
	if errors.As(err, &unreachable) {
		return fmt.Sprintf("cannot reach daemon (is it running?): %v", err)
	}
	return err.Error()
}

func printJobList(w io.Writer, jobs []daemon.JobResponse) {
	if len(jobs) == 0 {
		fmt.Fprintln(w, "no jobs")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tPHASE\tCONFIG\tLAST SYNC\tFILES\tBATCH\tERROR")
	for _, j := range jobs {
		errStr := j.Status.LastError
		if errStr == "" {
			errStr = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%s\t%s\n",
			j.ID, j.DisplayName(), humanize.Phase(j.Status.Phase, j.Status.Paused), j.ConfigPath, formatTime(j.Status.LastSync),
			j.Status.FilesTotal, formatBatch(j.Status), errStr)
	}
	tw.Flush()
}

func printJobDetail(w io.Writer, j daemon.JobResponse) {
	for _, line := range jobDetailLines(j) {
		fmt.Fprintln(w, line)
	}
}

// jobDetailLines renders a job's status as label/value lines. It is pure so the
// formatting can be tested without capturing stdout.
func jobDetailLines(j daemon.JobResponse) []string {
	lines := []string{
		fmt.Sprintf("id:            %s", j.ID),
	}
	if j.Name != "" {
		lines = append(lines, fmt.Sprintf("name:          %s", j.Name))
	}
	lines = append(lines, []string{
		fmt.Sprintf("config:        %s", j.ConfigPath),
		fmt.Sprintf("added:         %s", formatTime(j.AddedAt)),
		fmt.Sprintf("phase:         %s", humanize.Phase(j.Status.Phase, j.Status.Paused)),
		fmt.Sprintf("paused:        %s", yesNo(j.Status.Paused)),
		fmt.Sprintf("last sync:     %s", formatTime(j.Status.LastSync)),
		fmt.Sprintf("last success:  %s", formatTime(j.Status.LastSuccessfulSync)),
		fmt.Sprintf("files:         %d", j.Status.FilesTotal),
		fmt.Sprintf("eligible:      %d", j.Status.EligibleFiles),
		fmt.Sprintf("batch:         %s", formatBatch(j.Status)),
		fmt.Sprintf("bytes:         %s", humanize.BytePair(j.Status.BytesCompleted, j.Status.BytesTotal)),
	}...)

	if !j.Status.StartedAt.IsZero() {
		lines = append(lines, fmt.Sprintf("batch started: %s", formatTime(j.Status.StartedAt)))
	}
	if j.Status.CurrentFile != "" {
		lines = append(lines, fmt.Sprintf("current file:  %s", j.Status.CurrentFile))
		lines = append(lines, fmt.Sprintf("current bytes: %s",
			humanize.BytePair(j.Status.CurrentFileBytesCompleted, j.Status.CurrentFileBytesTotal)))
	}
	if j.Status.LastError != "" {
		lines = append(lines, fmt.Sprintf("error:         %s", j.Status.LastError))
	}
	return lines
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

// formatTime renders a timestamp, or "never" when it is unset.
func formatTime(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.Format("2006-01-02 15:04:05")
}

func formatBatch(status daemon.StatusResponse) string {
	if status.BatchTotal == 0 {
		return "-"
	}
	return fmt.Sprintf("%d/%d complete, %d failed, %d remaining",
		status.Completed, status.BatchTotal, status.Failed, status.Remaining)
}

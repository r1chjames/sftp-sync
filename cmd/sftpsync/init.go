package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/r1chjames/sftp-sync/internal/apiclient"
	"github.com/r1chjames/sftp-sync/internal/config"
	"github.com/r1chjames/sftp-sync/internal/humanize"
	"github.com/r1chjames/sftp-sync/internal/syncer"
	"gopkg.in/yaml.v3"
)

// initEnv holds everything the init wizard touches, so tests can run it
// against strings.Reader input and a temp config directory.
type initEnv struct {
	Stdin     io.Reader
	Stdout    io.Writer
	Stderr    io.Writer
	ConfigDir string
	DryRun    func(context.Context, *config.Config) syncer.DryRunResult
	Client    jobClient
}

func defaultInitEnv() initEnv {
	return initEnv{
		Stdin:     os.Stdin,
		Stdout:    os.Stdout,
		Stderr:    os.Stderr,
		ConfigDir: config.ExpandHome("~/.config/sftpsync/jobs"),
		DryRun:    dryRunForCLI,
	}
}

// initEnvForCLI is replaced in tests so init never touches the real machine.
var initEnvForCLI = defaultInitEnv

var errPromptEOF = errors.New("unexpected end of input")

type initPrompter struct {
	scanner *bufio.Scanner
	out     io.Writer
}

func newInitPrompter(stdin io.Reader, out io.Writer) *initPrompter {
	return &initPrompter{scanner: bufio.NewScanner(stdin), out: out}
}

func (p *initPrompter) ask(label, def string, validate func(string) error) (string, error) {
	for {
		if def != "" {
			fmt.Fprintf(p.out, "%s [%s]: ", label, def)
		} else {
			fmt.Fprintf(p.out, "%s: ", label)
		}
		if !p.scanner.Scan() {
			if err := p.scanner.Err(); err != nil {
				return "", err
			}
			return "", errPromptEOF
		}
		value := strings.TrimSpace(p.scanner.Text())
		if value == "" {
			value = def
		}
		if validate != nil {
			if err := validate(value); err != nil {
				fmt.Fprintf(p.out, "  %v\n", err)
				continue
			}
		}
		return value, nil
	}
}

func (p *initPrompter) confirm(label string, defaultYes bool) (bool, error) {
	hint := "y/N"
	if defaultYes {
		hint = "Y/n"
	}
	for {
		fmt.Fprintf(p.out, "%s [%s]: ", label, hint)
		if !p.scanner.Scan() {
			if err := p.scanner.Err(); err != nil {
				return false, err
			}
			return false, errPromptEOF
		}
		switch strings.ToLower(strings.TrimSpace(p.scanner.Text())) {
		case "":
			return defaultYes, nil
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		}
		fmt.Fprintln(p.out, "  please answer y or n")
	}
}

// initWizard wraps the prompter so a failure (EOF) short-circuits the rest of
// the prompts without repeating error checks after every answer.
type initWizard struct {
	p   *initPrompter
	err error
}

func (w *initWizard) ask(label, def string, validate func(string) error) string {
	if w.err != nil {
		return ""
	}
	value, err := w.p.ask(label, def, validate)
	if err != nil {
		w.err = err
		return ""
	}
	return value
}

func (w *initWizard) choose(label string, options []string, def string) string {
	if w.err != nil {
		return ""
	}
	validate := func(v string) error {
		for _, opt := range options {
			if v == opt {
				return nil
			}
		}
		return fmt.Errorf("choose one of: %s", strings.Join(options, ", "))
	}
	value, err := w.p.ask(fmt.Sprintf("%s (%s)", label, strings.Join(options, "/")), def, validate)
	if err != nil {
		w.err = err
		return ""
	}
	return value
}

type initSFTPFile struct {
	Host               string `yaml:"host"`
	Port               int    `yaml:"port"`
	User               string `yaml:"user"`
	PasswordFile       string `yaml:"password_file,omitempty"`
	PasswordKeychain   string `yaml:"password_keychain,omitempty"`
	PassphraseFile     string `yaml:"passphrase_file,omitempty"`
	PassphraseKeychain string `yaml:"passphrase_keychain,omitempty"`
	KeyPath            string `yaml:"key_path,omitempty"`
	RemotePath         string `yaml:"remote_path"`
}

type initSyncFile struct {
	Interval        string   `yaml:"interval"`
	Extensions      []string `yaml:"extensions"`
	FolderStructure string   `yaml:"folder_structure"`
	CollisionPolicy string   `yaml:"collision_policy"`
}

type initConfigFile struct {
	Name      string       `yaml:"name,omitempty"`
	SFTP      initSFTPFile `yaml:"sftp"`
	LocalPath string       `yaml:"local_path"`
	Sync      initSyncFile `yaml:"sync"`
}

func runInit(args []string, stdout, stderr io.Writer, c jobClient) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stderr, usageText)
			return exitOK
		}
		fmt.Fprintf(stderr, "init: %v\n", err)
		return usageError(stderr, "init")
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "init: unexpected argument: %s\n", fs.Arg(0))
		return usageError(stderr, "init")
	}

	env := initEnvForCLI()
	env.Stdout = stdout
	env.Stderr = stderr
	if c != nil {
		env.Client = c
	}
	return runInitEnv(env)
}

func runInitEnv(env initEnv) int {
	w := &initWizard{p: newInitPrompter(env.Stdin, env.Stdout)}

	name := w.ask("Job name (optional, e.g. Sony A7IV)", "", nil)
	host := w.ask("SFTP host", "", requireField("sftp.host"))
	portRaw := w.ask("Port", "22", validatePort)
	user := w.ask("User", "", requireField("sftp.user"))

	slug := slugify(name)
	if slug == "" {
		slug = slugify(host)
	}
	if slug == "" {
		slug = "job"
	}

	auth := w.choose("Auth method", []string{"agent", "key", "keychain", "password_file"}, "agent")
	if w.err != nil {
		return abortInit(env.Stderr, w.err)
	}

	var keyPath, passphraseFile, passphraseKeychain, passwordFile, passwordKeychain string
	switch auth {
	case "key":
		keyPath = w.ask("Key path", "", requireField("key_path"))
		passphraseFile = w.ask("Passphrase file (optional)", "", nil)
		passphraseKeychain = w.ask("Passphrase keychain entry (optional)", "", func(v string) error {
			if v != "" && passphraseFile != "" {
				return errors.New("set only one of passphrase_file and passphrase_keychain")
			}
			return nil
		})
	case "keychain":
		passwordKeychain = w.ask("Password keychain entry", "sftpsync/"+slug, requireField("password_keychain"))
	case "password_file":
		passwordFile = w.ask("Password file", "", requireField("password_file"))
	}
	if w.err != nil {
		return abortInit(env.Stderr, w.err)
	}

	remotePath := w.ask("Remote path (e.g. /photos)", "", requireField("sftp.remote_path"))
	localPath := w.ask("Local destination", "~/Pictures/sftp-sync", requireField("local_path"))
	folderStructure := w.choose("Photo organization", []string{"none", "year", "year_month", "year_month_day"}, "year_month")
	preset := w.choose("Extensions preset", []string{"photos", "raw+jpeg", "all", "custom"}, "photos")
	customExtensions := ""
	if preset == "custom" && w.err == nil {
		customExtensions = w.ask("Extensions (comma-separated, e.g. .jpg,.raw)", "", func(v string) error {
			if len(parseExtensions(v)) == 0 {
				return errors.New("enter at least one extension")
			}
			return nil
		})
	}
	collisionPolicy := w.choose("Collision policy", []string{"rename", "skip", "error"}, "rename")
	interval := w.ask("Poll interval", "60s", validateInterval)
	if w.err != nil {
		return abortInit(env.Stderr, w.err)
	}

	port, err := strconv.Atoi(portRaw)
	if err != nil {
		return failedf(env.Stderr, "invalid port: %v", err)
	}
	extensions := presetExtensions(preset)
	if preset == "custom" {
		extensions = parseExtensions(customExtensions)
	}

	data, err := yaml.Marshal(initConfigFile{
		Name: name,
		SFTP: initSFTPFile{
			Host:               host,
			Port:               port,
			User:               user,
			PasswordFile:       passwordFile,
			PasswordKeychain:   passwordKeychain,
			PassphraseFile:     passphraseFile,
			PassphraseKeychain: passphraseKeychain,
			KeyPath:            keyPath,
			RemotePath:         remotePath,
		},
		LocalPath: localPath,
		Sync: initSyncFile{
			Interval:        interval,
			Extensions:      extensions,
			FolderStructure: folderStructure,
			CollisionPolicy: collisionPolicy,
		},
	})
	if err != nil {
		return failedf(env.Stderr, "marshal config: %v", err)
	}

	configPath := filepath.Join(env.ConfigDir, slug+".yaml")
	if _, statErr := os.Stat(configPath); statErr == nil {
		overwrite, cerr := w.p.confirm(fmt.Sprintf("Config file %s already exists. Overwrite?", configPath), false)
		if cerr != nil {
			return abortInit(env.Stderr, cerr)
		}
		if !overwrite {
			fmt.Fprintln(env.Stderr, "init cancelled: existing config left unchanged")
			return exitFailure
		}
	} else if !os.IsNotExist(statErr) {
		return failedf(env.Stderr, "check %s: %v", configPath, statErr)
	}

	cfg, err := validateInitConfig(data)
	if err != nil {
		return failedf(env.Stderr, "invalid config: %v", err)
	}

	result := env.DryRun(context.Background(), cfg)
	printInitSummary(env.Stdout, result)
	if !result.OK() {
		saveAnyway, cerr := w.p.confirm("Save config anyway?", false)
		if cerr != nil {
			return abortInit(env.Stderr, cerr)
		}
		if !saveAnyway {
			fmt.Fprintln(env.Stderr, "init cancelled: no config saved")
			return exitFailure
		}
	}

	absPath, err := filepath.Abs(configPath)
	if err != nil {
		absPath = configPath
	}
	if err := saveInitConfig(absPath, data); err != nil {
		return failedf(env.Stderr, "save config: %v", err)
	}
	fmt.Fprintf(env.Stdout, "config saved: %s\n", absPath)

	addNow, cerr := w.p.confirm("Add this job to the running daemon now?", true)
	if cerr != nil {
		if errors.Is(cerr, errPromptEOF) {
			fmt.Fprintf(env.Stdout, "add the job later with: sftpsync add %s\n", absPath)
			return exitOK
		}
		return abortInit(env.Stderr, cerr)
	}
	if !addNow || env.Client == nil {
		fmt.Fprintf(env.Stdout, "add the job later with: sftpsync add %s\n", absPath)
		return exitOK
	}
	job, err := env.Client.AddJob(absPath)
	if err != nil {
		var unreachable *apiclient.UnreachableError
		if errors.As(err, &unreachable) {
			fmt.Fprintf(env.Stdout, "daemon is not reachable; start sftpsyncd and then run: sftpsync add %s\n", absPath)
		} else {
			fmt.Fprintf(env.Stdout, "could not add job: %s\nconfig saved; add it later with: sftpsync add %s\n", err, absPath)
		}
		return exitOK
	}
	fmt.Fprintf(env.Stdout, "added job %s\n", job.ID)
	return exitOK
}

func abortInit(stderr io.Writer, err error) int {
	if errors.Is(err, errPromptEOF) {
		fmt.Fprintln(stderr, "init aborted: unexpected end of input")
	} else {
		fmt.Fprintf(stderr, "init: %v\n", err)
	}
	return exitFailure
}

func requireField(field string) func(string) error {
	return func(v string) error {
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("%s is required", field)
		}
		return nil
	}
}

func validatePort(v string) error {
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 65535 {
		return errors.New("port must be a number between 1 and 65535")
	}
	return nil
}

func validateInterval(v string) error {
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return errors.New("interval must be a positive duration, e.g. 60s or 5m")
	}
	return nil
}

// slugify turns a job name or host into a safe config filename stem.
func slugify(s string) string {
	var b strings.Builder
	lastDash := true
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.TrimRight(b.String(), "-")
}

var initExtensionPresets = map[string][]string{
	"photos":   {".jpg", ".jpeg", ".png", ".heic", ".tiff"},
	"raw+jpeg": {".jpg", ".jpeg", ".heic", ".raw", ".cr2", ".cr3", ".arw", ".nef", ".dng", ".mov"},
	"all":      {},
}

func presetExtensions(preset string) []string {
	exts := initExtensionPresets[preset]
	out := make([]string, len(exts))
	copy(out, exts)
	return out
}

// parseExtensions splits a comma-separated list into lowercase extensions with
// a leading dot, preserving order and dropping duplicates.
func parseExtensions(raw string) []string {
	var exts []string
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		ext := strings.ToLower(strings.TrimSpace(part))
		if ext == "" {
			continue
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		if !seen[ext] {
			seen[ext] = true
			exts = append(exts, ext)
		}
	}
	return exts
}

func validateInitConfig(data []byte) (*config.Config, error) {
	tmp, err := os.CreateTemp("", "sftpsync-init-*.yaml")
	if err != nil {
		return nil, err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	return config.Load(name)
}

func saveInitConfig(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".init-*.yaml")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	tmpName = ""
	return nil
}

func printInitSummary(w io.Writer, result syncer.DryRunResult) {
	if result.OK() {
		fmt.Fprintln(w, "connected: yes")
		fmt.Fprintf(w, "remote files: %d (eligible: %d, bytes: %s)\n",
			result.RemoteFiles, result.EligibleFiles, humanize.Bytes(result.EligibleBytes))
	} else {
		fmt.Fprintf(w, "test failed: %s\n", result.Error)
	}
	for _, warning := range result.Warnings {
		fmt.Fprintf(w, "warning: %s\n", warning)
	}
}

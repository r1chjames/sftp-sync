package selfmanage

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ErrUninstallCancelled is returned when the purge confirmation is declined or
// stdin ends before an answer.
var ErrUninstallCancelled = errors.New("uninstall cancelled")

// UninstallOptions controls Uninstall.
type UninstallOptions struct {
	Purge bool
	Yes   bool
}

// Uninstall stops the daemon (best effort), removes the service unit, app and
// installed binaries, and only removes data/config directories when Purge is
// set and confirmed.
func Uninstall(env Env, opts UninstallOptions) error {
	stdout := stdoutOf(env)
	osName := osNameOf(env)

	if opts.Purge && !opts.Yes {
		confirmed, err := confirmPurge(stdinOf(env), stdout)
		if err != nil {
			return err
		}
		if !confirmed {
			return ErrUninstallCancelled
		}
	}

	home, err := homeDirOf(env)
	if err != nil {
		return err
	}

	if env.Shutdown != nil {
		_ = env.Shutdown()
	}

	switch osName {
	case "darwin":
		if err := removeLaunchAgent(env, home, stdout); err != nil {
			return err
		}
		if appPath := appPathOf(env, osName); appPath != "" {
			if err := removeIfExists(appPath); err != nil {
				return fmt.Errorf("remove %s: %w", appPath, err)
			}
		}
	case "linux":
		if err := removeSystemdUnit(env, home, stdout); err != nil {
			return err
		}
	}

	binDir, err := binDirOf(env)
	if err != nil {
		return err
	}
	for _, name := range []string{"sftpsync", "sftpsyncd"} {
		p := filepath.Join(binDir, name)
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", p, err)
		}
	}
	fmt.Fprintf(stdout, "removed binaries from %s\n", binDir)

	dataDir := filepath.Join(home, ".local", "share", "sftpsync")
	configDir := filepath.Join(home, ".config", "sftpsync")
	if opts.Purge {
		for _, dir := range []string{dataDir, configDir} {
			if err := os.RemoveAll(dir); err != nil {
				return fmt.Errorf("remove %s: %w", dir, err)
			}
		}
		fmt.Fprintf(stdout, "removed %s and %s\n", dataDir, configDir)
	} else {
		fmt.Fprintf(stdout, "preserved %s and %s (use --purge to remove)\n", dataDir, configDir)
	}

	fmt.Fprintln(stdout, "sftpsync uninstalled")
	return nil
}

func confirmPurge(stdin io.Reader, stdout io.Writer) (bool, error) {
	fmt.Fprint(stdout, "This will permanently delete sftpsync data and configuration. Continue? [y/N]: ")
	scanner := bufio.NewScanner(stdin)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return false, err
		}
		return false, nil
	}
	answer := strings.ToLower(strings.TrimSpace(scanner.Text()))
	return answer == "y" || answer == "yes", nil
}

func removeLaunchAgent(env Env, home string, stdout io.Writer) error {
	plist := filepath.Join(home, "Library", "LaunchAgents", launchAgentLabel+".plist")
	if _, err := os.Stat(plist); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	_ = runCommand(env, "launchctl", "bootout", fmt.Sprintf("gui/%d", os.Getuid()), plist)
	if err := os.Remove(plist); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", plist, err)
	}
	fmt.Fprintf(stdout, "removed LaunchAgent %s\n", plist)
	return nil
}

func removeSystemdUnit(env Env, home string, stdout io.Writer) error {
	unit := filepath.Join(home, ".config", "systemd", "user", "sftpsyncd.service")
	if _, err := os.Stat(unit); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	_ = runCommand(env, "systemctl", "--user", "disable", "--now", "sftpsyncd")
	if err := os.Remove(unit); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", unit, err)
	}
	_ = runCommand(env, "systemctl", "--user", "daemon-reload")
	fmt.Fprintf(stdout, "removed systemd user unit %s\n", unit)
	return nil
}

func removeIfExists(path string) error {
	if _, err := os.Lstat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return os.RemoveAll(path)
}

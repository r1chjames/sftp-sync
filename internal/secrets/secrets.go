package secrets

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// CommandRunner executes a command and returns its standard output.
type CommandRunner func(name string, args ...string) ([]byte, error)

var commandRunner CommandRunner = func(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).Output()
}

// ReadFileSecret reads a secret file, removing at most one trailing newline.
func ReadFileSecret(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("reading secret file: %w", err)
	}
	return string(trimTrailingNewline(data)), nil
}

// ExpandEnvStrict expands complete ${VAR} references using environment variables.
func ExpandEnvStrict(s string) (string, error) {
	var result strings.Builder
	for {
		start := strings.Index(s, "${")
		if start < 0 {
			result.WriteString(s)
			return result.String(), nil
		}
		result.WriteString(s[:start])
		s = s[start+2:]

		end := strings.IndexByte(s, '}')
		if end < 0 {
			result.WriteString("${")
			result.WriteString(s)
			return result.String(), nil
		}
		name := s[:end]
		value, ok := os.LookupEnv(name)
		if !ok {
			return "", fmt.Errorf("environment variable %s is not set", name)
		}
		result.WriteString(value)
		s = s[end+1:]
	}
}

// LookupKeychain looks up a secret reference on the current operating system.
func LookupKeychain(ref string) (string, error) {
	return lookupKeychain(ref, runtime.GOOS)
}

func lookupKeychain(ref, goos string) (string, error) {
	service, account := "sftpsync", ref
	if slash := strings.IndexByte(ref, '/'); slash >= 0 {
		service, account = ref[:slash], ref[slash+1:]
	}
	if service == "" || account == "" {
		return "", fmt.Errorf("keychain reference must include non-empty service and account")
	}

	var name string
	var args []string
	switch goos {
	case "darwin":
		name = "security"
		args = []string{"find-generic-password", "-w", "-s", service, "-a", account}
	case "linux":
		name = "secret-tool"
		args = []string{"lookup", "service", service, "account", account}
	default:
		return "", fmt.Errorf("keychain lookup is not supported on %s", goos)
	}

	output, err := commandRunner(name, args...)
	if err != nil {
		return "", fmt.Errorf("keychain lookup failed for %s/%s using %s", service, account, name)
	}
	return strings.TrimRight(string(output), "\r\n"), nil
}

func trimTrailingNewline(data []byte) []byte {
	if len(data) > 0 && data[len(data)-1] == '\n' {
		data = data[:len(data)-1]
		if len(data) > 0 && data[len(data)-1] == '\r' {
			data = data[:len(data)-1]
		}
	}
	return data
}

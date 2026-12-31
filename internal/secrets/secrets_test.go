package secrets

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReadFileSecret(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{name: "newline", content: "secret\n", want: "secret"},
		{name: "CRLF", content: "secret\r\n", want: "secret"},
		{name: "preserves spaces", content: "  leading and internal  spaces  \n", want: "  leading and internal  spaces  "},
		{name: "only one newline", content: "secret\n\n", want: "secret\n"},
		{name: "bare carriage return", content: "secret\r", want: "secret\r"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "secret")
			if err := os.WriteFile(path, []byte(tt.content), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := ReadFileSecret(path)
			if err != nil {
				t.Fatalf("ReadFileSecret() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("ReadFileSecret() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExpandEnvStrict(t *testing.T) {
	const name = "SECRETS_TEST_SET"
	t.Setenv(name, "value with spaces")

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "set", input: "before ${" + name + "} after", want: "before value with spaces after"},
		{name: "multiple", input: "${" + name + "}/${" + name + "}", want: "value with spaces/value with spaces"},
		{name: "literal", input: "literal text", want: "literal text"},
		{name: "bare variable", input: "$" + name, want: "$" + name},
		{name: "unterminated", input: "${" + name, want: "${" + name},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ExpandEnvStrict(tt.input)
			if err != nil {
				t.Fatalf("ExpandEnvStrict() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("ExpandEnvStrict() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExpandEnvStrictUnset(t *testing.T) {
	const name = "SECRETS_TEST_UNSET"
	t.Setenv(name, "temporary")
	if err := os.Unsetenv(name); err != nil {
		t.Fatal(err)
	}

	got, err := ExpandEnvStrict("before ${" + name + "} after")
	if err == nil {
		t.Fatal("ExpandEnvStrict() error = nil, want unset-variable error")
	}
	if got != "" {
		t.Fatalf("ExpandEnvStrict() = %q, want empty result on error", got)
	}
	want := "environment variable " + name + " is not set"
	if err.Error() != want {
		t.Fatalf("ExpandEnvStrict() error = %q, want %q", err, want)
	}
}

func TestLookupKeychainArgv(t *testing.T) {
	tests := []struct {
		name     string
		goos     string
		ref      string
		wantName string
		wantArgs []string
		output   string
		want     string
	}{
		{
			name:     "darwin",
			goos:     "darwin",
			ref:      "service/account",
			wantName: "security",
			wantArgs: []string{"find-generic-password", "-w", "-s", "service", "-a", "account"},
			output:   "darwin-secret\r\n",
			want:     "darwin-secret",
		},
		{
			name:     "linux default service",
			goos:     "linux",
			ref:      "account",
			wantName: "secret-tool",
			wantArgs: []string{"lookup", "service", "sftpsync", "account", "account"},
			output:   "linux-secret\n",
			want:     "linux-secret",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oldRunner := commandRunner
			t.Cleanup(func() { commandRunner = oldRunner })
			commandRunner = func(name string, args ...string) ([]byte, error) {
				if name != tt.wantName {
					t.Errorf("command name = %q, want %q", name, tt.wantName)
				}
				if !reflect.DeepEqual(args, tt.wantArgs) {
					t.Errorf("command args = %#v, want %#v", args, tt.wantArgs)
				}
				return []byte(tt.output), nil
			}

			got, err := lookupKeychain(tt.ref, tt.goos)
			if err != nil {
				t.Fatalf("lookupKeychain() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("lookupKeychain() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLookupKeychainUnsupportedOS(t *testing.T) {
	oldRunner := commandRunner
	t.Cleanup(func() { commandRunner = oldRunner })
	commandRunner = func(name string, args ...string) ([]byte, error) {
		t.Fatal("commandRunner called for unsupported OS")
		return nil, nil
	}

	_, err := lookupKeychain("account", "plan9")
	if err == nil {
		t.Fatal("lookupKeychain() error = nil, want unsupported-OS error")
	}
	if !strings.Contains(err.Error(), "plan9") {
		t.Fatalf("lookupKeychain() error = %q, want OS name", err)
	}
}

func TestLookupKeychainRejectsEmptyParts(t *testing.T) {
	for _, ref := range []string{"", "/account", "service/", "/"} {
		t.Run(ref, func(t *testing.T) {
			oldRunner := commandRunner
			t.Cleanup(func() { commandRunner = oldRunner })
			commandRunner = func(name string, args ...string) ([]byte, error) {
				t.Fatal("commandRunner called for invalid reference")
				return nil, nil
			}
			if _, err := lookupKeychain(ref, "linux"); err == nil {
				t.Fatalf("lookupKeychain(%q) error = nil, want validation error", ref)
			}
		})
	}
}

func TestLookupKeychainErrorDoesNotLeakSecret(t *testing.T) {
	const secret = "super-secret-value"
	oldRunner := commandRunner
	t.Cleanup(func() { commandRunner = oldRunner })
	commandRunner = func(name string, args ...string) ([]byte, error) {
		return []byte(secret + "\n"), errors.New("command failed with " + secret)
	}

	_, err := lookupKeychain("account", "linux")
	if err == nil {
		t.Fatal("lookupKeychain() error = nil, want command error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("lookupKeychain() error contains secret: %q", err)
	}
}

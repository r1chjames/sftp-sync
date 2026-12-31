package menubar

import (
	"errors"
	"strings"
	"testing"
)

func TestRevealCommandForOS(t *testing.T) {
	hostile := "/tmp/My Photos; rm -rf /"
	tests := []struct {
		goos string
		want string
	}{
		{goos: "darwin", want: "open"},
		{goos: "linux", want: "xdg-open"},
	}
	for _, tt := range tests {
		t.Run(tt.goos, func(t *testing.T) {
			name, args := RevealCommandForOS(tt.goos, hostile)
			if name != tt.want {
				t.Fatalf("program = %q, want %q", name, tt.want)
			}
			if len(args) != 1 || args[0] != hostile {
				t.Fatalf("args = %q, want the path unmodified as one argv entry", args)
			}
		})
	}
}

func TestCopyCommandForOSDarwin(t *testing.T) {
	name, args, err := CopyCommandForOS("darwin", func(string) (string, error) {
		t.Fatal("darwin must not look up Linux clipboard tools")
		return "", errors.New("unexpected")
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if name != "pbcopy" || len(args) != 0 {
		t.Fatalf("command = %q %q, want pbcopy with no args", name, args)
	}
}

func TestCopyCommandForOSLinux(t *testing.T) {
	tests := []struct {
		name        string
		installed   []string
		wantName    string
		wantArgs    []string
		wantErrPart string
	}{
		{
			name:      "prefers wl-copy when available",
			installed: []string{"wl-copy", "xclip", "xsel"},
			wantName:  "wl-copy",
		},
		{
			name:      "falls back to xclip without wl-copy",
			installed: []string{"xclip", "xsel"},
			wantName:  "xclip",
			wantArgs:  []string{"-selection", "clipboard"},
		},
		{
			name:      "falls back to xsel without wl-copy or xclip",
			installed: []string{"xsel"},
			wantName:  "xsel",
			wantArgs:  []string{"--clipboard", "--input"},
		},
		{
			name:        "clear error when none installed",
			installed:   nil,
			wantErrPart: "no clipboard tool found",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookPath := func(name string) (string, error) {
				for _, inst := range tt.installed {
					if name == inst {
						return "/usr/bin/" + name, nil
					}
				}
				return "", errors.New("not found")
			}
			name, args, err := CopyCommandForOS("linux", lookPath)
			if tt.wantErrPart != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErrPart) {
					t.Fatalf("error = %v, want it to contain %q", err, tt.wantErrPart)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if name != tt.wantName {
				t.Fatalf("program = %q, want %q", name, tt.wantName)
			}
			if strings.Join(args, " ") != strings.Join(tt.wantArgs, " ") {
				t.Fatalf("args = %q, want %q", args, tt.wantArgs)
			}
		})
	}
}

func TestCopyCommandForOSUnsupported(t *testing.T) {
	if _, _, err := CopyCommandForOS("plan9", nil); err == nil {
		t.Fatal("expected an error for an unsupported OS")
	}
}

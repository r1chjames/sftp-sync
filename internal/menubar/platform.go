package menubar

import (
	"errors"
	"fmt"
	"os/exec"
)

// RevealCommandForOS returns the program and arguments used to reveal a path in
// the desktop file manager on goos.
//
// The path is a single argv entry and is never passed through a shell, so a
// path containing spaces, quotes, or shell metacharacters cannot be interpreted
// as additional commands.
func RevealCommandForOS(goos, path string) (string, []string) {
	if goos == "darwin" {
		return "open", []string{path}
	}
	return "xdg-open", []string{path}
}

// CopyCommandForOS returns the program and arguments used to put text on the
// clipboard on goos. The text is written to the program's standard input, never
// as an argument or through a shell.
//
// On Linux, wl-copy is preferred because it works on Wayland sessions where
// xclip and xsel do not; xclip and xsel are the X11 fallbacks. lookPath reports
// whether a program is installed; nil uses exec.LookPath.
func CopyCommandForOS(goos string, lookPath func(string) (string, error)) (string, []string, error) {
	switch goos {
	case "darwin":
		return "pbcopy", nil, nil
	case "linux":
	default:
		return "", nil, fmt.Errorf("clipboard copy is not supported on %s", goos)
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	candidates := []struct {
		name string
		args []string
	}{
		{name: "wl-copy"},
		{name: "xclip", args: []string{"-selection", "clipboard"}},
		{name: "xsel", args: []string{"--clipboard", "--input"}},
	}
	for _, candidate := range candidates {
		if _, err := lookPath(candidate.name); err == nil {
			return candidate.name, candidate.args, nil
		}
	}
	return "", nil, errors.New("no clipboard tool found: install wl-clipboard (wl-copy), xclip, or xsel")
}

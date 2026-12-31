package logfile

import (
	"os"
	"path/filepath"

	"github.com/r1chjames/sftp-sync/internal/config"
)

// DefaultMaxBytes is the size at which the daemon log is rotated.
const DefaultMaxBytes int64 = 10 << 20 // 10 MiB

// DefaultPath is the canonical daemon log location shared by the LaunchAgent,
// sftpsyncbar, and the Open Daemon Log action.
func DefaultPath() string {
	return config.ExpandHome("~/.local/share/sftpsync/sftpsyncd.log")
}

// RotateIfOversize renames path to path+".1" when it exists and is at least
// maxBytes, replacing any previous backup. It returns nil when the file does
// not exist or is below the cap.
func RotateIfOversize(path string, maxBytes int64) error {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Size() < maxBytes {
		return nil
	}
	return os.Rename(path, path+".1")
}

// Open creates the parent directory, rotates an oversize log, and opens path
// for appending.
func Open(path string, maxBytes int64) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, err
	}
	if err := RotateIfOversize(path, maxBytes); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
}

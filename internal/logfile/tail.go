package logfile

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

var followInterval = 100 * time.Millisecond

// Options configures Run.
type Options struct {
	Path   string
	JobID  string
	Lines  int
	Follow bool
	Out    io.Writer
}

// Run prints the last Lines matching entries in a log file and optionally
// follows appended entries until ctx is canceled.
func Run(ctx context.Context, opts Options) error {
	if opts.Lines < 1 {
		return fmt.Errorf("lines must be at least 1")
	}
	if opts.Out == nil {
		opts.Out = os.Stdout
	}

	f, err := os.Open(opts.Path)
	if err != nil {
		return err
	}
	defer f.Close()

	content, err := io.ReadAll(f)
	if err != nil {
		return err
	}

	lines := splitLines(content)
	if opts.JobID != "" {
		lines = filterLines(lines, opts.JobID)
	}
	if len(lines) > opts.Lines {
		lines = lines[len(lines)-opts.Lines:]
	}
	for _, line := range lines {
		fmt.Fprintln(opts.Out, line)
	}

	if !opts.Follow {
		return nil
	}

	offset := int64(len(content))
	ticker := time.NewTicker(followInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			info, err := f.Stat()
			if err != nil {
				return err
			}
			size := info.Size()
			if size < offset {
				offset = 0
				if _, err := f.Seek(0, 0); err != nil {
					return err
				}
			}
			if size <= offset {
				continue
			}

			buf := make([]byte, size-offset)
			n, err := f.ReadAt(buf, offset)
			if err != nil && err != io.EOF {
				return err
			}
			offset += int64(n)
			lines := splitLines(buf[:n])
			if opts.JobID != "" {
				lines = filterLines(lines, opts.JobID)
			}
			for _, line := range lines {
				fmt.Fprintln(opts.Out, line)
			}
		}
	}
}

func splitLines(content []byte) []string {
	if len(content) == 0 {
		return nil
	}
	text := strings.TrimSuffix(string(content), "\n")
	return strings.Split(text, "\n")
}

func filterLines(lines []string, jobID string) []string {
	filtered := make([]string, 0, len(lines))
	for _, line := range lines {
		if matchesJob(line, jobID) {
			filtered = append(filtered, line)
		}
	}
	return filtered
}

func matchesJob(line, jobID string) bool {
	var rec struct {
		JobID string `json:"job_id"`
	}
	if err := json.Unmarshal([]byte(line), &rec); err == nil {
		return rec.JobID == jobID
	}

	return containsToken(line, "job_id="+jobID) || containsToken(line, "job "+jobID)
}

func containsToken(line, token string) bool {
	for start := 0; start <= len(line)-len(token); {
		i := strings.Index(line[start:], token)
		if i < 0 {
			return false
		}
		i += start
		end := i + len(token)
		if (i == 0 || !isWordByte(line[i-1])) && (end == len(line) || !isWordByte(line[end])) {
			return true
		}
		start = i + 1
	}
	return false
}

func isWordByte(b byte) bool {
	return b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_'
}

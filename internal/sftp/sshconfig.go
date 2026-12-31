package sftp

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/r1chjames/sftp-sync/internal/config"
)

// sshConfigValues contains the connection settings resolved from an SSH config.
type sshConfigValues struct {
	HostName      string
	Port          int
	User          string
	IdentityFiles []string
}

type sshHostPattern struct {
	pattern string
	negated bool
}

type sshConfigBlock struct {
	matchAll      bool
	patterns      []sshHostPattern
	hostName      string
	port          int
	user          string
	identityFiles []string
}

// ResolveSSHConfig resolves alias using the current user's SSH config.
func ResolveSSHConfig(alias string) (sshConfigValues, error) {
	configPath := config.ExpandHome("~/.ssh/config")
	file, err := os.Open(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return sshConfigValues{}, nil
		}
		return sshConfigValues{}, fmt.Errorf("open SSH config %q: %w", configPath, err)
	}
	defer file.Close()

	blocks, err := parseSSHConfig(file)
	if err != nil {
		return sshConfigValues{}, fmt.Errorf("parse SSH config %q: %w", configPath, err)
	}
	return resolveSSHConfig(blocks, alias), nil
}

func parseSSHConfig(r io.Reader) ([]sshConfigBlock, error) {
	var blocks []sshConfigBlock
	current := -1
	scanner := bufio.NewScanner(r)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		separator := strings.IndexAny(line, " \t=")
		if separator <= 0 {
			continue
		}
		key := line[:separator]
		value := strings.TrimSpace(line[separator:])
		if strings.HasPrefix(value, "=") {
			value = strings.TrimSpace(value[1:])
		}

		switch strings.ToLower(key) {
		case "host":
			block := sshConfigBlock{}
			for _, pattern := range strings.Fields(value) {
				hostPattern := sshHostPattern{pattern: pattern}
				if strings.HasPrefix(pattern, "!") {
					hostPattern.negated = true
					hostPattern.pattern = pattern[1:]
				}
				block.patterns = append(block.patterns, hostPattern)
			}
			blocks = append(blocks, block)
			current = len(blocks) - 1
		case "hostname", "port", "user", "identityfile":
			if current == -1 {
				blocks = append(blocks, sshConfigBlock{matchAll: true})
				current = len(blocks) - 1
			}
			block := &blocks[current]
			fields := strings.Fields(value)
			if len(fields) == 0 {
				continue
			}

			switch strings.ToLower(key) {
			case "hostname":
				if block.hostName == "" {
					block.hostName = fields[0]
				}
			case "port":
				if block.port == 0 {
					port, err := strconv.Atoi(fields[0])
					if err == nil && port >= 1 && port <= 65535 {
						block.port = port
					}
				}
			case "user":
				if block.user == "" {
					block.user = fields[0]
				}
			case "identityfile":
				block.identityFiles = append(block.identityFiles, config.ExpandHome(value))
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan SSH config: %w", err)
	}
	return blocks, nil
}

func resolveSSHConfig(blocks []sshConfigBlock, alias string) sshConfigValues {
	var values sshConfigValues
	for _, block := range blocks {
		if !sshConfigBlockMatches(block, alias) {
			continue
		}
		if values.HostName == "" {
			values.HostName = block.hostName
		}
		if values.Port == 0 {
			values.Port = block.port
		}
		if values.User == "" {
			values.User = block.user
		}
		values.IdentityFiles = append(values.IdentityFiles, block.identityFiles...)
	}
	return values
}

func sshConfigBlockMatches(block sshConfigBlock, alias string) bool {
	if block.matchAll {
		return true
	}

	alias = strings.ToLower(alias)
	positiveMatch := false
	for _, pattern := range block.patterns {
		matched, err := path.Match(strings.ToLower(pattern.pattern), alias)
		if err != nil {
			continue
		}
		if pattern.negated {
			if matched {
				return false
			}
		} else if matched {
			positiveMatch = true
		}
	}
	return positiveMatch
}

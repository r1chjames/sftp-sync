package config

import (
	"fmt"
	"path"
	"strings"
)

func normalizeGlobPath(p string) string {
	for strings.HasPrefix(p, "./") || strings.HasPrefix(p, "/") {
		if strings.HasPrefix(p, "./") {
			p = p[2:]
		} else {
			p = p[1:]
		}
	}
	return p
}

type globMatcher struct {
	segments []string
}

func compileGlob(pattern string) (globMatcher, error) {
	normalized := normalizeGlobPath(pattern)
	if normalized == "" {
		return globMatcher{}, fmt.Errorf("empty glob pattern")
	}
	segments := strings.Split(normalized, "/")
	for _, seg := range segments {
		if seg == "**" {
			continue
		}
		if _, err := path.Match(seg, ""); err != nil {
			return globMatcher{}, err
		}
	}
	return globMatcher{segments: segments}, nil
}

func (m globMatcher) match(remotePath string) bool {
	return matchGlobSegments(m.segments, strings.Split(normalizeGlobPath(remotePath), "/"))
}

func matchGlobSegments(pattern, name []string) bool {
	if len(pattern) == 0 {
		return len(name) == 0
	}
	if pattern[0] == "**" {
		return matchGlobSegments(pattern[1:], name) ||
			(len(name) > 0 && matchGlobSegments(pattern, name[1:]))
	}
	if len(name) == 0 {
		return false
	}
	ok, err := path.Match(pattern[0], name[0])
	return err == nil && ok && matchGlobSegments(pattern[1:], name[1:])
}

func compileGlobs(patterns []string) ([]globMatcher, error) {
	matchers := make([]globMatcher, 0, len(patterns))
	for _, pattern := range patterns {
		m, err := compileGlob(pattern)
		if err != nil {
			return nil, fmt.Errorf("%q: %w", pattern, err)
		}
		matchers = append(matchers, m)
	}
	return matchers, nil
}

func matchesAnyGlob(matchers []globMatcher, remotePath string) bool {
	for _, m := range matchers {
		if m.match(remotePath) {
			return true
		}
	}
	return false
}

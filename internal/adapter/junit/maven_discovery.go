package junit

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

func mavenPattern(pattern string) (*regexp.Regexp, error) {
	pattern = strings.TrimSpace(pattern)
	if raw, ok := strings.CutPrefix(pattern, "%regex["); ok && strings.HasSuffix(raw, "]") {
		return regexp.Compile("^(?:" + strings.TrimSuffix(raw, "]") + ")$")
	}
	pattern = strings.TrimSuffix(strings.TrimSuffix(pattern, ".java"), ".class")
	if !strings.Contains(pattern, "/") {
		pattern = "**/" + strings.ReplaceAll(pattern, ".", "/")
	}
	pattern += ".class"
	var expr strings.Builder
	expr.WriteByte('^')
	for len(pattern) > 0 {
		switch {
		case strings.HasPrefix(pattern, "**/"):
			expr.WriteString("(?:.*/)?")
			pattern = pattern[3:]
		case strings.HasPrefix(pattern, "**"):
			expr.WriteString(".*")
			pattern = pattern[2:]
		case pattern[0] == '*':
			expr.WriteString("[^/]*")
			pattern = pattern[1:]
		case pattern[0] == '?':
			expr.WriteString("[^/]")
			pattern = pattern[1:]
		default:
			i := strings.IndexAny(pattern, "*?")
			if i < 0 {
				i = len(pattern)
			}
			expr.WriteString(regexp.QuoteMeta(pattern[:i]))
			pattern = pattern[i:]
		}
	}
	expr.WriteByte('$')
	return regexp.Compile(expr.String())
}

func compileMavenPatterns(patterns []string) ([]*regexp.Regexp, error) {
	var result []*regexp.Regexp
	for _, pattern := range patterns {
		parts := []string{pattern}
		if !strings.HasPrefix(strings.TrimSpace(pattern), "%regex[") {
			parts = strings.Split(pattern, ",")
		}
		for _, part := range parts {
			if strings.TrimSpace(part) == "" {
				continue
			}
			re, err := mavenPattern(part)
			if err != nil {
				return nil, fmt.Errorf("invalid Maven test pattern %q: %w", part, err)
			}
			result = append(result, re)
		}
	}
	return result, nil
}

func matchesMavenPattern(patterns []*regexp.Regexp, path string) bool {
	for _, pattern := range patterns {
		if pattern.MatchString(path) {
			return true
		}
	}
	return false
}

func mavenClassNode(task, class string) node {
	return node{Task: task, ClassName: class, Path: []string{class}}
}

func discoverMavenClasses(target mavenTarget, emit adapter.Emit) error {
	includes, err := compileMavenPatterns(target.Includes)
	if err != nil {
		return err
	}
	excludes, err := compileMavenPatterns(target.Excludes)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	err = filepath.WalkDir(target.ClassesDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".class") {
			return nil
		}
		rel, err := filepath.Rel(target.ClassesDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !matchesMavenPattern(includes, rel) || matchesMavenPattern(excludes, rel) {
			return nil
		}
		name := strings.ReplaceAll(strings.TrimSuffix(rel, ".class"), "/", ".")
		class, _, _ := strings.Cut(name, "$")
		if !seen[class] {
			seen[class] = true
			emit(event.NodeDiscovered(mavenClassNode(target.Task, class).id(), "", class, event.KindSuite, nil))
		}
		return nil
	})
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

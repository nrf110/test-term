package bun

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

// File identities use relative paths, which can never start with a slash.
const runtimeID = "bun:/runtime"

// fileIdentity normalizes file URLs and path aliases before computing the stable
// project-relative identity. Existing symlinks are resolved for both operands so
// Bun's real paths (notably /private/tmp on macOS) match static discovery.
func fileIdentity(root, path string) (id string, abs string, err error) {
	if path == "file:" {
		return "", "", fmt.Errorf("Bun file URL has no path")
	}
	// Opaque file:relative names are valid raw paths, not absolute file URLs.
	if strings.HasPrefix(path, "file:/") {
		parsed, parseErr := url.Parse(path)
		if parseErr != nil {
			return "", "", parseErr
		}
		if parsed.Host != "" && parsed.Host != "localhost" {
			return "", "", fmt.Errorf("non-local Bun file URL %q", path)
		}
		path = filepath.FromSlash(parsed.Path)
		if !filepath.IsAbs(path) {
			return "", "", fmt.Errorf("Bun file URL has no path")
		}
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return "", "", err
	}
	if canonical, resolveErr := filepath.EvalSymlinks(root); resolveErr == nil {
		root = canonical
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	abs = filepath.Clean(path)
	if canonical, resolveErr := filepath.EvalSymlinks(abs); resolveErr == nil {
		abs = canonical
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return "", "", err
	}
	return "bun:" + filepath.ToSlash(rel), abs, nil
}

func childIdentity(parent, kind, name string, line, occurrence int) string {
	return parent + "::" + kind + ":" + url.QueryEscape(name) + "@" + strconv.Itoa(line) + "#" + strconv.Itoa(occurrence)
}

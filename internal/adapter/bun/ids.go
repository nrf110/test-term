package bun

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

// File identities escape colons so raw paths cannot impersonate child identities.
const runtimeID = "bun:/runtime"

// fileIdentity normalizes file URLs and path aliases before computing the stable
// project-relative identity. Existing aliases resolve to the filesystem's spelling
// so Bun's canonical runtime paths match discovery on case-insensitive volumes.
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
	if canonical, resolveErr := canonicalPath(root); resolveErr == nil {
		root = canonical
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	abs = filepath.Clean(path)
	if canonical, resolveErr := canonicalPath(abs); resolveErr == nil {
		abs = canonical
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return "", "", err
	}
	return "bun:" + fileIDEscapes.Replace(filepath.ToSlash(rel)), abs, nil
}

var fileIDEscapes = strings.NewReplacer("%", "%25", ":", "%3A")

func fileDisplayName(id string) string {
	name, _ := url.PathUnescape(strings.TrimPrefix(id, "bun:"))
	return name
}

func childIdentity(parent, kind, name string, line, occurrence int) string {
	return parent + "::" + kind + ":" + url.QueryEscape(name) + "@" + strconv.Itoa(line) + "#" + strconv.Itoa(occurrence)
}

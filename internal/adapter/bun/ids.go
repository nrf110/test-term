package bun

import (
	"fmt"
	"net/url"
	"os"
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
	root, err = absolutePath(root)
	if err != nil {
		return "", "", err
	}
	if canonical, resolveErr := canonicalPath(root); resolveErr == nil {
		root = canonical
	} else {
		root = filepath.Clean(root)
	}
	path = joinPath(root, path)
	if canonical, resolveErr := canonicalPath(path); resolveErr == nil {
		abs = canonical
	} else {
		abs = filepath.Clean(path)
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return "", "", err
	}
	return "bun:" + fileIDEscapes.Replace(filepath.ToSlash(rel)), abs, nil
}

// joinPath deliberately retains parent components until filesystem resolution:
// link/../source may name a different file from Clean(link/../source).
func joinPath(root, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return root + string(filepath.Separator) + path
}

// absolutePath preserves symlink-sensitive components, unlike filepath.Abs.
func absolutePath(path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	root, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if volume := filepath.VolumeName(path); volume != "" {
		// Drive-relative Windows paths use that drive's working directory.
		root, err = filepath.Abs(volume + ".")
		if err != nil {
			return "", err
		}
		path = path[len(volume):]
	}
	if len(path) > 0 && os.IsPathSeparator(path[0]) {
		return filepath.VolumeName(root) + path, nil
	}
	return joinPath(root, path), nil
}

var fileIDEscapes = strings.NewReplacer("%", "%25", ":", "%3A")

func fileDisplayName(id string) string {
	name, _ := url.PathUnescape(strings.TrimPrefix(id, "bun:"))
	return name
}

func childIdentity(parent, kind, name string, line, occurrence int) string {
	return parent + "::" + kind + ":" + url.QueryEscape(name) + "@" + strconv.Itoa(line) + "#" + strconv.Itoa(occurrence)
}

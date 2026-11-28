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
// project-relative identity (absolute on a different Windows volume). Existing
// aliases resolve to the filesystem's spelling so runtime paths match discovery.
func fileIdentity(root, path string) (id string, abs string, err error) {
	if strings.EqualFold(path, "file:") {
		return "", "", fmt.Errorf("bun file URL has no path")
	}
	// Opaque file:relative names are valid raw paths, not absolute file URLs.
	if len(path) > len("file:") && strings.EqualFold(path[:len("file:")], "file:") && path[len("file:")] == '/' {
		parsed, parseErr := url.Parse(path)
		if parseErr != nil {
			return "", "", parseErr
		}
		if parsed.Host != "" && !strings.EqualFold(parsed.Host, "localhost") {
			return "", "", fmt.Errorf("non-local Bun file URL %q", path)
		}
		path = parsed.Path
		if filepath.Separator == '\\' && len(path) >= 3 && path[0] == '/' && path[2] == ':' {
			path = path[1:]
		}
		path = filepath.FromSlash(path)
		if !filepath.IsAbs(path) {
			return "", "", fmt.Errorf("bun file URL has no path")
		}
	}
	root, err = absolutePath(root)
	if err != nil {
		return "", "", err
	}
	root = identityPath(root)
	abs = identityPath(joinPath(root, path))
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		if !filepath.IsAbs(abs) {
			return "", "", err
		}
		rel = abs
	}
	return "bun:" + fileIDEscapes.Replace(filepath.ToSlash(rel)), abs, nil
}

// identityPath permits generated sources that do not exist yet, but resolves
// their existing ancestors before cleaning any remaining parent components.
// Strict filesystem callers continue to use canonicalPath directly.
func identityPath(path string) string {
	volumeLen := len(filepath.VolumeName(path))
	// Match EvalSymlinks' drive spelling even when the volume is unavailable.
	if volumeLen == 2 && path[1] == ':' && path[0] >= 'a' && path[0] <= 'z' {
		path = strings.ToUpper(path[:1]) + path[1:]
	}
	prefix := path
	for {
		canonical, err := canonicalPath(prefix)
		if err == nil {
			if len(prefix) == len(path) {
				return canonical
			}
			return filepath.Clean(canonical + string(filepath.Separator) + path[len(prefix):])
		}
		if !os.IsNotExist(err) {
			return filepath.Clean(path)
		}
		// filepath.Dir would clean link/.. before the filesystem sees it.
		for len(prefix) > volumeLen+1 && os.IsPathSeparator(prefix[len(prefix)-1]) {
			prefix = prefix[:len(prefix)-1]
		}
		parent, _ := filepath.Split(prefix)
		if parent == "" || parent == prefix {
			return filepath.Clean(path)
		}
		for len(parent) > volumeLen+1 && os.IsPathSeparator(parent[len(parent)-1]) {
			parent = parent[:len(parent)-1]
		}
		prefix = parent
	}
}

// joinPath deliberately retains parent components until filesystem resolution:
// link/../source may name a different file from Clean(link/../source).
func joinPath(root, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	if filepath.Separator == '\\' && len(path) > 0 && os.IsPathSeparator(path[0]) {
		return filepath.VolumeName(root) + path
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

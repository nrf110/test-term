// Package bun adapts Bun's native test runner with static file discovery and
// live inspector reporting. Selected tests and suites run their containing files,
// not an exact test-name filter.
package bun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"
	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

// Adapter integrates Bun's native tests. Runtime protocol IDs belong to one run;
// only stable source locations and containing files persist between runs.
type Adapter struct {
	mu         sync.RWMutex
	locs       map[string]event.Location
	files      map[string]string
	diagnostic bool
}

// New returns a ready Bun adapter.
func New() *Adapter {
	return &Adapter{locs: make(map[string]event.Location), files: make(map[string]string)}
}

// Name implements adapter.Adapter.
func (a *Adapter) Name() string { return "bun" }

var (
	testFileRe = regexp.MustCompile(`(?:\.test|_test|\.spec|_spec)\.(?:js|jsx|ts|tsx|mjs|cjs|mts|cts)$`)
	// Deliberately recognize commands, not arbitrary mentions of Bun in scripts.
	bunTestCommandRe = regexp.MustCompile(`(?:^|;|&&|\|\|)\s*(?:[A-Za-z_][A-Za-z0-9_]*=(?:"[^"]*"|'[^']*'|[^\s;&|]*)\s+)*(?:env\s+(?:[A-Za-z_][A-Za-z0-9_]*=(?:"[^"]*"|'[^']*'|[^\s;&|]*)\s+)*)?bun\s+test(?:\s|$|;|&&|\|\|)`)
	bunTestImportRe  = regexp.MustCompile(`\b(?:import|export)\b\s*(?:type\s+)?(?:\*\s*(?:as\s+[\w$]+\s*)?|\{[^}]*\}\s*|[\w$]+\s*(?:,\s*(?:\*\s+as\s+[\w$]+\s*|\{[^}]*\}\s*))?)from\s*["']bun:test["']|\bimport\s*["']bun:test["']|\b(?:import|require)\s*\(\s*["']bun:test["']\s*\)`)
	skipDirs         = map[string]bool{
		"node_modules": true, "vendor": true, "testdata": true,
		"dist": true, "build": true, "coverage": true,
	}
)

// Detect uses the nearest package.json or bunfig.toml boundary. A Bun package
// manager or lockfile alone is not evidence that the native test runner is used.
func (a *Adapter) Detect(dir string) (adapter.Detection, bool) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return adapter.Detection{}, false
	}
	root := abs
	for candidate := abs; ; candidate = filepath.Dir(candidate) {
		if projectMarker(candidate, "package.json") || projectMarker(candidate, "bunfig.toml") {
			root = candidate
			break
		}
		if filepath.Dir(candidate) == candidate {
			break
		}
	}
	if packageRunsBunTests(root) {
		return adapter.Detection{RootDir: root}, true
	}
	config, err := readTestConfig(root)
	if err == nil && config.Test != nil {
		return adapter.Detection{RootDir: root}, true
	}
	found := false
	_ = walkTestFiles(context.Background(), root, func(path string) error {
		contents, err := os.ReadFile(path)
		if err == nil && bunTestImportRe.Match(contents) {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	if !found {
		return adapter.Detection{}, false
	}
	return adapter.Detection{RootDir: root}, true
}

func projectMarker(dir, name string) bool {
	info, err := os.Stat(filepath.Join(dir, name))
	return err == nil && !info.IsDir()
}

func packageRunsBunTests(root string) bool {
	contents, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return false
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if json.Unmarshal(contents, &pkg) != nil {
		return false
	}
	for _, command := range pkg.Scripts {
		if bunTestCommandRe.MatchString(command) {
			return true
		}
	}
	return false
}

type bunConfig struct {
	Test *struct {
		Root string `toml:"root"`
	} `toml:"test"`
}

func readTestConfig(root string) (bunConfig, error) {
	var config bunConfig
	_, err := toml.DecodeFile(filepath.Join(root, "bunfig.toml"), &config)
	if errors.Is(err, fs.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		return config, fmt.Errorf("read Bun test configuration: %w", err)
	}
	return config, nil
}

// walkTestFiles is shared by import-based detection and static discovery. The
// root itself is never excluded, even when explicitly pointed into testdata.
func walkTestFiles(ctx context.Context, root string, visit func(string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if canonical, err := filepath.EvalSymlinks(root); err == nil {
		root = canonical
	}
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path != root && (skipDirs[entry.Name()] || strings.HasPrefix(entry.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !testFileRe.MatchString(entry.Name()) {
			return nil
		}
		if err := visit(path); err != nil {
			return err
		}
		return ctx.Err()
	})
}

// Discover emits only file roots without invoking Bun or importing project code.
// Bun remains authoritative about runtime-loaded files and advanced settings.
func (a *Adapter) Discover(ctx context.Context, dir string, emit adapter.Emit) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	config, err := readTestConfig(root)
	if err != nil {
		return err
	}
	walkRoot := root
	if config.Test != nil && config.Test.Root != "" {
		walkRoot = config.Test.Root
		if !filepath.IsAbs(walkRoot) {
			walkRoot = filepath.Join(root, walkRoot)
		}
	}
	return walkTestFiles(ctx, walkRoot, func(path string) error {
		id, abs, err := fileIdentity(root, path)
		if err != nil {
			return err
		}
		loc := event.Location{File: abs}
		a.mu.Lock()
		a.locs[id] = loc
		a.files[id] = abs
		a.mu.Unlock()
		emit(event.NodeDiscovered(id, "", strings.TrimPrefix(id, "bun:"), event.KindFile, &loc))
		return nil
	})
}

// Locate returns a cached source location for a stable node identity.
func (a *Adapter) Locate(nodeID string) (event.Location, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	loc, ok := a.locs[nodeID]
	return loc, ok
}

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
	mu          sync.RWMutex
	locs        map[string]event.Location
	files       map[string]string
	entrypoints map[string]string // Canonical file to its discovered runnable alias.
	diagnostic  bool
}

// New returns a ready Bun adapter.
func New() *Adapter {
	return &Adapter{locs: make(map[string]event.Location), files: make(map[string]string)}
}

// Name implements adapter.Adapter.
func (a *Adapter) Name() string { return "bun" }

var (
	testFileRe = regexp.MustCompile(`(?:\.test|_test|\.spec|_spec)\.(?:js|jsx|ts|tsx|mjs|cjs|mts|cts)$`)
	skipDirs   = map[string]bool{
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
		if err == nil && importsBunTests(string(contents), path) {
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
	var pkg map[string]json.RawMessage
	if json.Unmarshal(contents, &pkg) != nil {
		return false
	}
	var scripts map[string]json.RawMessage
	if json.Unmarshal(pkg["scripts"], &scripts) != nil {
		return false
	}
	for _, value := range scripts {
		var command string
		if json.Unmarshal(value, &command) == nil && runsBunTests(command) {
			return true
		}
	}
	return false
}

type bunConfig struct {
	Test *bunTestConfig
}

type bunTestConfig struct {
	Root string
}

func readTestConfig(root string) (bunConfig, error) {
	var config bunConfig
	// Struct decoding is case-insensitive, unlike Bun's exact test/root keys.
	var document map[string]any
	_, err := toml.DecodeFile(filepath.Join(root, "bunfig.toml"), &document)
	if errors.Is(err, fs.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		return config, fmt.Errorf("read Bun test configuration: %w", err)
	}
	if table, ok := document["test"]; ok {
		fields, ok := table.(map[string]any)
		if !ok {
			return config, errors.New("read Bun test configuration: test must be a table")
		}
		config.Test = &bunTestConfig{}
		if value, ok := fields["root"]; ok {
			value, ok := value.(string)
			if !ok {
				return config, errors.New("read Bun test configuration: test.root must be a string")
			}
			config.Test.Root = value
		}
	}
	return config, nil
}

// walkTestFiles is shared by import-based detection and static discovery. The
// root itself is never excluded, even when explicitly pointed into testdata.
func walkTestFiles(ctx context.Context, root string, visit func(string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	canonical, err := canonicalPath(root)
	if err != nil {
		return err
	}
	root = canonical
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
	walkRoot, err := canonicalPath(root)
	if err != nil {
		return err
	}
	if config.Test != nil && config.Test.Root != "" {
		if filepath.IsAbs(config.Test.Root) {
			walkRoot = config.Test.Root
		} else {
			walkRoot = filepath.Join(walkRoot, config.Test.Root)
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
		if path != abs {
			if a.entrypoints == nil {
				a.entrypoints = make(map[string]string)
			}
			a.entrypoints[abs] = path
		}
		a.mu.Unlock()
		emit(event.NodeDiscovered(id, "", fileDisplayName(id), event.KindFile, &loc))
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

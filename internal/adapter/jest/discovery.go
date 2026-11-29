// Package jest adapts Jest projects using the runner's own configuration and test listing.
package jest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

type Adapter struct {
	mu           sync.Mutex
	locs         map[string]event.Location
	runtime      bool
	fileChildren map[string]bool
}

func New() *Adapter { return &Adapter{locs: make(map[string]event.Location)} }

func (a *Adapter) Name() string { return "jest" }

var configNames = []string{
	"jest.config.js", "jest.config.ts", "jest.config.mjs", "jest.config.cjs",
	"jest.config.cts", "jest.config.mts", "jest.config.json",
}

var jestScript = regexp.MustCompile(`(?:^|&&|\|\||[;|])\s*(?:cross-env\s+)?(?:[A-Za-z_][A-Za-z_0-9]*=[^\s]+\s+)*(?:(?:npx|bunx)(?:\s+--no-install)?\s+|(?:npm|pnpm)\s+exec\s+(?:--\s+)?|yarn\s+(?:run\s+)?|pnpm\s+|bun\s+x\s+)?(?:\./)?(?:node_modules/\.bin/)?jest(?:\.cmd)?(?:\s|$|[;&|])`)

func (a *Adapter) Detect(dir string) (adapter.Detection, bool) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return adapter.Detection{}, false
	}
	for d := abs; ; d = filepath.Dir(d) {
		if jestConfigFile(d) != "" || packageMentionsJest(d) {
			return adapter.Detection{RootDir: d}, true
		}
		if filepath.Dir(d) == d {
			return adapter.Detection{}, false
		}
	}
}

func jestConfigFile(dir string) string {
	for _, name := range configNames {
		path := filepath.Join(dir, name)
		if fi, err := os.Stat(path); err == nil && !fi.IsDir() {
			return path
		}
	}
	return ""
}

func packageMentionsJest(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return false
	}
	var pkg struct {
		Jest                 json.RawMessage   `json:"jest"`
		Dependencies         map[string]string `json:"dependencies"`
		DevDependencies      map[string]string `json:"devDependencies"`
		PeerDependencies     map[string]string `json:"peerDependencies"`
		OptionalDependencies map[string]string `json:"optionalDependencies"`
		Scripts              map[string]string `json:"scripts"`
	}
	if json.Unmarshal(data, &pkg) != nil {
		return false
	}
	if len(pkg.Jest) != 0 && string(pkg.Jest) != "null" {
		return true
	}
	for _, deps := range []map[string]string{pkg.Dependencies, pkg.DevDependencies, pkg.PeerDependencies, pkg.OptionalDependencies} {
		for _, name := range []string{"jest", "jest-cli"} {
			if _, exists := deps[name]; exists {
				return true
			}
		}
	}
	for _, script := range pkg.Scripts {
		if jestScript.MatchString(script) {
			return true
		}
	}
	return false
}

func jestCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	abs, err := filepath.Abs(dir)
	if err == nil {
		for d := abs; ; d = filepath.Dir(d) {
			local := filepath.Join(d, "node_modules", ".bin", "jest")
			if fi, err := os.Stat(local); err == nil && !fi.IsDir() {
				cmd := exec.CommandContext(ctx, local, args...)
				cmd.Dir = dir
				configureCancellation(cmd)
				return cmd
			}
			if filepath.Dir(d) == d {
				break
			}
		}
	}
	cmd := exec.CommandContext(ctx, "npx", append([]string{"--no-install", "jest"}, args...)...)
	cmd.Dir = dir
	configureCancellation(cmd)
	return cmd
}

type project struct {
	ID, Name, RootDir string
	Args              []string
}

func (p project) fileName(absPath string) string {
	if rel, err := filepath.Rel(p.RootDir, absPath); err == nil {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(absPath)
}

type projectConfig struct {
	ID          string          `json:"id"`
	RootDir     string          `json:"rootDir"`
	DisplayName json.RawMessage `json:"displayName"`
}

func (p projectConfig) name() string {
	var name string
	if json.Unmarshal(p.DisplayName, &name) == nil {
		return name
	}
	var display struct{ Name string }
	_ = json.Unmarshal(p.DisplayName, &display)
	return display.Name
}

type showConfig struct {
	Configs      []projectConfig            `json:"configs"`
	GlobalConfig map[string]json.RawMessage `json:"globalConfig"`
}

func resolveProjects(ctx context.Context, dir string) ([]project, error) {
	out, err := jestOutput(ctx, dir, "--showConfig")
	if err != nil {
		return nil, err
	}
	var config showConfig
	if err := decodeJestJSON(out, '{', &config); err != nil {
		return nil, fmt.Errorf("decode Jest --showConfig: %w", err)
	}
	return config.projects(dir)
}

func (c showConfig) projects(dir string) ([]project, error) {
	if len(c.Configs) == 0 {
		return nil, fmt.Errorf("jest --showConfig returned no projects")
	}
	displayCounts := make(map[string]int, len(c.Configs))
	idCounts := make(map[string]int, len(c.Configs))
	for _, p := range c.Configs {
		displayCounts[p.name()]++
		idCounts[p.ID]++
	}
	entries, err := c.projectEntries(dir)
	if err != nil {
		return nil, err
	}
	projects := make([]project, 0, len(c.Configs))
	for i, cfg := range c.Configs {
		if cfg.RootDir == "" {
			return nil, fmt.Errorf("jest project %d has no rootDir", i+1)
		}
		root := cfg.RootDir
		if !filepath.IsAbs(root) {
			root = filepath.Join(dir, root)
		}
		root, err = filepath.Abs(root)
		if err != nil {
			return nil, err
		}
		id := cfg.ID
		if id == "" || idCounts[id] > 1 {
			hash := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%d", id, root, cfg.name(), i)))
			id = fmt.Sprintf("%x", hash)
		}
		name := cfg.name()
		if name == "" {
			name, err = filepath.Rel(dir, root)
			if err != nil {
				name = root
			} else if name == "." {
				name = filepath.Base(root)
			}
			name = filepath.ToSlash(name)
		}
		p := project{ID: id, Name: name, RootDir: root}
		if len(c.Configs) > 1 {
			if display := cfg.name(); display != "" && displayCounts[display] == 1 {
				p.Args = []string{"--selectProjects", display}
			} else {
				if len(entries) != len(c.Configs) {
					return nil, fmt.Errorf("cannot isolate Jest project %q: project entries do not match normalized configs", name)
				}
				isolated, err := c.isolateProject(dir, p, entries[i])
				if err != nil {
					return nil, fmt.Errorf("isolate Jest project %q: %w", name, err)
				}
				p.Args = []string{"--config", isolated}
			}
		}
		projects = append(projects, p)
	}
	// Untitled projects can share a root, and display names can be duplicated.
	// Keep their labels distinct without using them as identities.
	nameCounts := make(map[string]int, len(projects))
	for _, p := range projects {
		nameCounts[p.Name]++
	}
	for i := range projects {
		p := &projects[i]
		if nameCounts[p.Name] > 1 {
			p.Name = fmt.Sprintf("%s (%d)", p.Name, i+1)
		}
	}
	return projects, nil
}

// Jest expands project globs while normalizing globalConfig.projects. Its next
// config-reading pass skips existing files that cannot be Jest configs.
func (c showConfig) projectEntries(dir string) ([]json.RawMessage, error) {
	var entries []json.RawMessage
	if data := c.GlobalConfig["projects"]; len(data) > 0 {
		if err := json.Unmarshal(data, &entries); err != nil {
			return nil, fmt.Errorf("decode Jest projects: %w", err)
		}
	}
	out := entries[:0]
	for _, entry := range entries {
		var path string
		if json.Unmarshal(entry, &path) == nil && path != "" {
			if !filepath.IsAbs(path) {
				path = filepath.Join(dir, path)
			}
			if info, err := os.Lstat(path); err == nil && !info.IsDir() {
				switch filepath.Ext(path) {
				case ".js", ".ts", ".mjs", ".cjs", ".cts", ".mts", ".json":
				default:
					continue
				}
			}
		}
		out = append(out, entry)
	}
	return out, nil
}

// --selectProjects only accepts display names. For unnamed or duplicate-name
// projects pass a wrapper containing the original configuration for just one
// project, preserving root-level options such as globalSetup and testTimeout.
func (c showConfig) isolateProject(dir string, p project, entry json.RawMessage) (string, error) {
	var path string
	if json.Unmarshal(entry, &path) == nil && path != "" {
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		path, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		cwd, err := filepath.Abs(dir)
		if err != nil {
			return "", err
		}
		if path == cwd {
			// Jest reuses the wrapper config if the sole project is cwd.
			// Point at the real config file to make it read that instead.
			path = jestConfigFile(path)
			if path == "" {
				path = filepath.Join(cwd, "package.json")
			}
		}
		entry, _ = json.Marshal(path)
	} else {
		var inline map[string]json.RawMessage
		if err := json.Unmarshal(entry, &inline); err != nil || inline == nil {
			return "", fmt.Errorf("invalid inline project configuration")
		}
		// Inline paths are resolved relative to the original config file, not
		// necessarily to the invocation directory.
		inline["rootDir"], _ = json.Marshal(p.RootDir)
		entry, _ = json.Marshal(inline)
	}
	wrapper := map[string]json.RawMessage{}
	for _, key := range []string{
		"bail", "collectCoverage", "collectCoverageFrom", "coverageDirectory", "coverageProvider", "coverageReporters", "coverageThreshold",
		"detectLeaks", "detectOpenHandles", "errorOnDeprecated", "expand", "filter", "forceExit", "globalSetup", "globalTeardown", "logHeapUsage",
		"maxConcurrency", "maxWorkers", "noStackTrace", "notify", "notifyMode", "openHandlesTimeout", "randomize", "reporters", "rootDir",
		"skipFilter", "snapshotFormat", "testFailureExitCode", "testResultsProcessor", "testSequencer", "testTimeout", "verbose", "waitForUnhandledRejections",
		"watchman", "workerIdleMemoryLimit", "workerThreads",
	} {
		if value := c.GlobalConfig[key]; len(value) != 0 && string(value) != "null" {
			wrapper[key] = value
		}
	}
	if len(wrapper["rootDir"]) == 0 {
		wrapper["rootDir"], _ = json.Marshal(dir)
	}
	wrapper["projects"], _ = json.Marshal([]json.RawMessage{entry})
	data, err := json.Marshal(wrapper)
	return string(data), err
}

// Jest reuses a JSON --config argument even for file-backed child projects.
// Passing the wrapper as a config file instead lets Jest load each child.
func materializeJestConfig(args []string) ([]string, func(), error) {
	for i := 0; i+1 < len(args); i++ {
		if args[i] != "--config" || !strings.HasPrefix(args[i+1], "{") {
			continue
		}
		file, err := os.CreateTemp("", "test-term-jest-config-*.json")
		if err != nil {
			return nil, nil, err
		}
		cleanup := func() { _ = os.Remove(file.Name()) }
		_, writeErr := file.WriteString(args[i+1])
		closeErr := file.Close()
		if writeErr != nil {
			cleanup()
			return nil, nil, writeErr
		}
		if closeErr != nil {
			cleanup()
			return nil, nil, closeErr
		}
		actual := append([]string(nil), args...)
		actual[i+1] = file.Name()
		return actual, cleanup, nil
	}
	return args, func() {}, nil
}

// Jest's config modules may write to stdout before Jest prints its JSON.
// Decode the complete final document, including when a log has no newline.
func decodeJestJSON(out []byte, start byte, target any) error {
	err := json.Unmarshal(out, target)
	if err == nil {
		return nil
	}
	for candidate := bytes.TrimSpace(out); ; {
		i := bytes.IndexByte(candidate, start)
		if i < 0 {
			return err
		}
		candidate = candidate[i:]
		if json.Valid(candidate) {
			return json.Unmarshal(candidate, target)
		}
		candidate = candidate[1:]
	}
}

func jestOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	actual, cleanup, err := materializeJestConfig(args)
	if err != nil {
		return nil, fmt.Errorf("materialize Jest config: %w", err)
	}
	defer cleanup()
	cmd := jestCommand(ctx, dir, actual...)
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if exit, ok := err.(*exec.ExitError); ok && len(exit.Stderr) != 0 {
			return nil, fmt.Errorf("jest %s: %w: %s", args[0], err, strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, fmt.Errorf("jest %s: %w", args[0], err)
	}
	return out, nil
}

func (a *Adapter) Discover(ctx context.Context, dir string, emit adapter.Emit) error {
	projects, err := resolveProjects(ctx, dir)
	if err != nil {
		return err
	}
	for _, p := range projects {
		args := append([]string{"--listTests", "--json", "--runInBand", "--watch=false", "--watchAll=false", "--passWithNoTests"}, p.Args...)
		out, err := jestOutput(ctx, dir, args...)
		if err != nil {
			return fmt.Errorf("list Jest project %q: %w", p.Name, err)
		}
		var files []string
		if err := decodeJestJSON(out, '[', &files); err != nil {
			return fmt.Errorf("decode Jest --listTests for %q: %w", p.Name, err)
		}
		sort.Strings(files)
		projectID := projectNodeID(p.ID)
		emit(event.NodeDiscovered(projectID, "", p.Name, event.KindSuite, nil))
		seen := make(map[string]bool, len(files))
		for _, path := range files {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !filepath.IsAbs(path) {
				path = filepath.Join(p.RootDir, path)
			}
			path = filepath.Clean(path)
			if seen[path] {
				continue
			}
			seen[path] = true
			id := fileNodeID(p.ID, path)
			loc := event.Location{File: path}
			a.remember(id, loc)
			emit(event.NodeDiscovered(id, projectID, p.fileName(path), event.KindFile, &loc))
		}
	}
	return nil
}

func (a *Adapter) remember(id string, loc event.Location) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.locs == nil {
		a.locs = make(map[string]event.Location)
	}
	a.locs[id] = loc
}

func (a *Adapter) Locate(id string) (event.Location, bool) {
	a.mu.Lock()
	loc, ok := a.locs[id]
	a.mu.Unlock()
	if !ok {
		if n, valid := splitNodeID(id); valid && n.File != "" {
			return event.Location{File: n.File}, true
		}
	}
	return loc, ok
}

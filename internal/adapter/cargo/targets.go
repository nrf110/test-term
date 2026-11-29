package cargo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

type target struct {
	packageID, packageName, packageDir, kind, name, source string
	workspaceRoot, executable, runnerTarget                string
}

func (t target) packageNodeID() string { return "cargo:package:" + url.QueryEscape(t.packageID) }

func (t target) id() string {
	return t.packageNodeID() + "::" + t.kind + ":" + url.QueryEscape(t.name)
}

func (t target) displayName() string { return t.kind + " " + t.name }

type cargoMetadata struct {
	Packages         []metadataPackage `json:"packages"`
	WorkspaceMembers []string          `json:"workspace_members"`
	WorkspaceRoot    string            `json:"workspace_root"`
	TargetDirectory  string            `json:"target_directory"`
}

type metadataPackage struct {
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	ManifestPath string           `json:"manifest_path"`
	Targets      []metadataTarget `json:"targets"`
	manifest     packageManifest
}

type metadataTarget struct {
	Kind             []string `json:"kind"`
	Name             string   `json:"name"`
	SrcPath          string   `json:"src_path"`
	Doctest          bool     `json:"doctest"`
	RequiredFeatures []string `json:"required-features"`
}

type packageManifest struct {
	Lib     manifestTarget   `toml:"lib"`
	Bin     []manifestTarget `toml:"bin"`
	Test    []manifestTarget `toml:"test"`
	Example []manifestTarget `toml:"example"`
	Bench   []manifestTarget `toml:"bench"`
}

type manifestTarget struct {
	Name    string `toml:"name"`
	Path    string `toml:"path"`
	Harness *bool  `toml:"harness"`
}

func (p metadataPackage) customHarness(kind string, target metadataTarget) bool {
	var declared []manifestTarget
	switch kind {
	case "lib":
		return p.manifest.Lib.Harness != nil && !*p.manifest.Lib.Harness
	case "bin":
		declared = p.manifest.Bin
	case "test":
		declared = p.manifest.Test
	case "example":
		declared = p.manifest.Example
	case "bench":
		declared = p.manifest.Bench
	}
	for _, entry := range declared {
		if entry.Harness == nil || *entry.Harness {
			continue
		}
		if entry.Name != "" {
			if entry.Name == target.Name {
				return true
			}
			continue
		}
		if entry.Path != "" {
			path := entry.Path
			if !filepath.IsAbs(path) {
				path = filepath.Join(filepath.Dir(p.ManifestPath), path)
			}
			if filepath.Clean(path) == filepath.Clean(target.SrcPath) {
				return true
			}
		}
		if entry.Name == "" && entry.Path == "" {
			return true
		}
	}
	return false
}

type compilerMessage struct {
	Reason    string         `json:"reason"`
	PackageID string         `json:"package_id"`
	Target    metadataTarget `json:"target"`
	Profile   struct {
		Test bool `json:"test"`
	} `json:"profile"`
	Executable *string  `json:"executable"`
	Features   []string `json:"features"`
	Message    struct {
		Level    string `json:"level"`
		Rendered string `json:"rendered"`
	} `json:"message"`
}

func discoverTargets(ctx context.Context, dir string) ([]target, error) {
	out, err := cargoDiscoveryOutput(ctx, dir, "metadata", "--no-deps", "--format-version", "1")
	if err != nil {
		return nil, err
	}
	var metadata cargoMetadata
	if err := json.Unmarshal(out, &metadata); err != nil {
		return nil, fmt.Errorf("decode cargo metadata: %w", err)
	}
	packages := workspacePackages(metadata)
	for _, pkg := range packages {
		// Cargo marks harness=false executables as test artifacts too. Reading
		// the manifest prevents discovery from invoking their arbitrary main().
		if _, err := toml.DecodeFile(pkg.ManifestPath, &pkg.manifest); err != nil {
			return nil, fmt.Errorf("read cargo manifest %s: %w", pkg.ManifestPath, err)
		}
	}

	out, err = cargoDiscoveryOutput(ctx, dir, "test", "--workspace", "--tests", "--no-run", "--message-format=json")
	if err != nil {
		return nil, err
	}
	messages, err := decodeCompilerMessages(out)
	if err != nil {
		return nil, err
	}
	var host string
	for _, msg := range messages {
		if msg.isTestExecutable() {
			host, err = rustcHost(ctx, dir)
			if err != nil {
				return nil, err
			}
			break
		}
	}
	return collectTargets(metadata, packages, messages, host)
}

func (msg compilerMessage) isTestExecutable() bool {
	return msg.Reason == "compiler-artifact" && msg.Profile.Test && msg.Executable != nil && *msg.Executable != ""
}

func rustcHost(ctx context.Context, dir string) (string, error) {
	rustc := os.Getenv("RUSTC")
	if rustc == "" {
		rustc = "rustc"
	}
	cmd := exec.CommandContext(ctx, rustc, "-vV")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%s -vV: %w", rustc, err)
	}
	for line := range strings.SplitSeq(string(out), "\n") {
		if host, ok := strings.CutPrefix(line, "host: "); ok && strings.TrimSpace(host) != "" {
			return strings.TrimSpace(host), nil
		}
	}
	return "", fmt.Errorf("%s -vV did not report a host target", rustc)
}

func executableRunnerTarget(targetDirectory, executable, host string) (string, error) {
	if filepath.IsAbs(targetDirectory) && filepath.IsAbs(executable) {
		rel, err := filepath.Rel(targetDirectory, executable)
		if err == nil && filepath.IsLocal(rel) {
			parts := strings.Split(rel, string(filepath.Separator))
			// Cargo's old layout uses deps/examples; newer versions place
			// executable artifacts in build/<package>/<hash>/out.
			n := len(parts)
			prefix := -1
			switch {
			case (n == 3 || n == 4) && (parts[n-2] == "deps" || parts[n-2] == "examples"):
				prefix = n - 3
			case (n == 6 || n == 7) && parts[n-5] == "build" && parts[n-2] == "out":
				prefix = n - 6
			}
			if prefix >= 0 {
				if prefix == 1 && parts[0] != host {
					return "", fmt.Errorf("cargo test target %q is not the host target %q; cross-target testing is unsupported", parts[0], host)
				}
				return host, nil
			}
		}
	}
	return "", fmt.Errorf("unsupported Cargo test executable path %q under target directory %q", executable, targetDirectory)
}

func cargoDiscoveryOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := cargoCommand(ctx, dir, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var details strings.Builder
		details.WriteString(strings.TrimSpace(stderr.String()))
		if args[0] == "test" {
			// With JSON output rustc's diagnostics are on stdout, not stderr.
			messages, _ := decodeCompilerMessages(stdout.Bytes())
			for _, msg := range messages {
				if msg.Reason == "compiler-message" && msg.Message.Level == "error" && msg.Message.Rendered != "" {
					details.WriteByte('\n')
					details.WriteString(strings.TrimSpace(msg.Message.Rendered))
				}
			}
		}
		if detail := strings.TrimSpace(details.String()); detail != "" {
			return nil, fmt.Errorf("cargo %s: %w\n%s", strings.Join(args, " "), err, detail)
		}
		return nil, fmt.Errorf("cargo %s: %w", strings.Join(args, " "), err)
	}
	return stdout.Bytes(), nil
}

func decodeCompilerMessages(out []byte) ([]compilerMessage, error) {
	var messages []compilerMessage
	for line := range bytes.SplitSeq(out, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var msg compilerMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			return messages, fmt.Errorf("decode cargo compiler message: %w", err)
		}
		if msg.Reason == "compiler-artifact" || msg.Reason == "compiler-message" {
			messages = append(messages, msg)
		}
	}
	return messages, nil
}

func targetKind(kinds []string) string {
	for _, kind := range kinds {
		switch kind {
		case "lib", "rlib", "dylib", "cdylib", "staticlib", "proc-macro":
			return "lib"
		case "bin", "test", "example", "bench":
			return kind
		}
	}
	return ""
}

func workspacePackages(metadata cargoMetadata) map[string]*metadataPackage {
	members := make(map[string]bool, len(metadata.WorkspaceMembers))
	for _, id := range metadata.WorkspaceMembers {
		members[id] = true
	}
	packages := make(map[string]*metadataPackage, len(members))
	for i := range metadata.Packages {
		pkg := &metadata.Packages[i]
		if members[pkg.ID] {
			packages[pkg.ID] = pkg
		}
	}
	return packages
}

func collectTargets(metadata cargoMetadata, packages map[string]*metadataPackage, messages []compilerMessage, host string) ([]target, error) {
	seen := make(map[string]string)
	executableOwners := make(map[string]string)
	var targets []target
	add := func(pkg *metadataPackage, mt metadataTarget, kind, executable, runnerTarget string) error {
		t := target{
			packageID:     pkg.ID,
			packageName:   pkg.Name,
			packageDir:    filepath.Dir(pkg.ManifestPath),
			kind:          kind,
			name:          mt.Name,
			source:        mt.SrcPath,
			workspaceRoot: metadata.WorkspaceRoot,
			executable:    executable,
			runnerTarget:  runnerTarget,
		}
		id := t.id()
		if prior, ok := seen[id]; ok {
			if prior != executable {
				return fmt.Errorf("cargo target %s has multiple test executables %q and %q", t.id(), prior, executable)
			}
			return nil
		}
		seen[id] = executable
		targets = append(targets, t)
		return nil
	}

	// A package can have several feature sets when Cargo resolves host and
	// target dependencies separately. Prefer the normal library artifact for
	// doctests, then a lib test artifact, then another artifact of the package.
	type observation struct {
		priority int
		names    []string
	}
	features := make(map[string]observation)
	for _, msg := range messages {
		var runnerTarget string
		if msg.isTestExecutable() {
			executable := *msg.Executable
			var err error
			runnerTarget, err = executableRunnerTarget(metadata.TargetDirectory, executable, host)
			if err != nil {
				return nil, err
			}
			owner := (target{packageID: msg.PackageID, kind: targetKind(msg.Target.Kind), name: msg.Target.Name}).id()
			if prior, ok := executableOwners[executable]; ok && prior != owner {
				return nil, fmt.Errorf("cargo test executable %q belongs to both %s and %s", executable, prior, owner)
			}
			executableOwners[executable] = owner
		}
		pkg, ok := packages[msg.PackageID]
		if msg.Reason != "compiler-artifact" || !ok {
			continue
		}
		kind := targetKind(msg.Target.Kind)
		names := msg.Features
		if !slices.IsSorted(names) {
			names = slices.Clone(names)
			slices.Sort(names)
		}
		priority := 1
		if kind == "lib" {
			priority = 2
			if !msg.Profile.Test {
				priority = 3
			}
		}
		prior := features[pkg.ID]
		if kind != "" && (priority > prior.priority || (priority == prior.priority && slices.Compare(names, prior.names) > 0)) {
			features[pkg.ID] = observation{priority: priority, names: names}
		}
		if kind != "" && msg.isTestExecutable() && !pkg.customHarness(kind, msg.Target) {
			if err := add(pkg, msg.Target, kind, *msg.Executable, runnerTarget); err != nil {
				return nil, err
			}
		}
	}

	// Cargo does not compile doctests in a --no-run invocation.
	for _, pkg := range packages {
		for _, mt := range pkg.Targets {
			if !mt.Doctest || targetKind(mt.Kind) != "lib" {
				continue
			}
			names := features[pkg.ID].names
			enabled := true
			for _, feature := range mt.RequiredFeatures {
				if !slices.Contains(names, feature) {
					enabled = false
					break
				}
			}
			if enabled {
				if err := add(pkg, mt, "doc", "", ""); err != nil {
					return nil, err
				}
			}
		}
	}

	sort.Slice(targets, func(i, j int) bool {
		a, b := targets[i], targets[j]
		if a.packageName != b.packageName {
			return a.packageName < b.packageName
		}
		if a.kind != b.kind {
			return a.kind < b.kind
		}
		if a.name != b.name {
			return a.name < b.name
		}
		return a.packageID < b.packageID
	})
	return targets, nil
}

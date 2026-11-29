package jest

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nrf110/test-term/internal/event"
)

func writeJestTestFile(t *testing.T, dir, path, contents string) {
	t.Helper()
	full := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(contents), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestDetectJest(t *testing.T) {
	tests := []struct {
		name, path, content string
		want                bool
	}{
		{"config js", "jest.config.js", "", true},
		{"config ts", "jest.config.ts", "", true},
		{"config mts", "jest.config.mts", "", true},
		{"config json", "jest.config.json", "{}", true},
		{"package config", "package.json", `{"jest": {"testMatch": ["**/*.test.js"]}}`, true},
		{"dependency", "package.json", `{"dependencies": {"jest": "^30"}}`, true},
		{"dev dependency", "package.json", `{"devDependencies": {"jest-cli": "^30"}}`, true},
		{"script", "package.json", `{"scripts": {"test": "cross-env NODE_ENV=test pnpm exec jest --ci"}}`, true},
		{"npx script", "package.json", `{"scripts": {"test": "npx --no-install jest"}}`, true},
		{"vitest", "package.json", `{"devDependencies": {"vitest": "^4", "@jest/globals": "^30"}, "scripts": {"test": "vitest run"}}`, false},
		{"bun", "package.json", `{"scripts": {"test": "bun test"}, "dependencies": {"jest-mock": "^30"}}`, false},
		{"jest-related tooling only", "package.json", `{"devDependencies": {"eslint-plugin-jest": "^29", "@types/jest": "^30"}, "name": "jest-library"}`, false},
		{"arbitrary reference", "package.json", `{"scripts": {"test": "echo jest", "lint": "eslint --plugin jest"}}`, false},
		{"test file alone", "sample.test.js", "", false},
		{"similar config name", "jest.config.js.sample", "", false},
		{"broken package", "package.json", `{"jest":`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeJestTestFile(t, dir, tt.path, tt.content)
			got, ok := New().Detect(dir)
			if ok != tt.want || (ok && got.RootDir != dir) {
				t.Fatalf("Detect = %+v, %v; want %s, %v", got, ok, dir, tt.want)
			}
		})
	}
}

func TestDetectNearestJestRoot(t *testing.T) {
	root := t.TempDir()
	writeJestTestFile(t, root, "jest.config.cjs", "")
	child := filepath.Join(root, "packages", "app", "src")
	if err := os.MkdirAll(child, 0755); err != nil {
		t.Fatal(err)
	}
	a := New()
	got, ok := a.Detect(child)
	if !ok || got.RootDir != root {
		t.Fatalf("Detect root = %+v, %v; want %s", got, ok, root)
	}
	app := filepath.Dir(child)
	writeJestTestFile(t, app, "package.json", `{"devDependencies": {"jest": "30"}}`)
	got, ok = a.Detect(child)
	if !ok || got.RootDir != app {
		t.Fatalf("Detect nested = %+v, %v; want %s", got, ok, app)
	}
}

func TestJestCommandPrefersHoistedBinary(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "packages", "app")
	if err := os.MkdirAll(child, 0755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join("node_modules", ".bin", "jest")
	writeJestTestFile(t, root, bin, "")
	cmd := jestCommand(context.Background(), child, "--showConfig")
	if cmd.Path != filepath.Join(root, bin) || cmd.Dir != child || !reflect.DeepEqual(cmd.Args[1:], []string{"--showConfig"}) {
		t.Fatalf("unexpected command: %+v", cmd)
	}
	writeJestTestFile(t, child, bin, "")
	cmd = jestCommand(context.Background(), child, "--showConfig")
	if cmd.Path != filepath.Join(child, bin) {
		t.Fatalf("command path = %s, want child-local binary", cmd.Path)
	}
}

func TestProjectIsolationPreservesConfig(t *testing.T) {
	root := t.TempDir()
	writeJestTestFile(t, root, "jest.config.cjs", "")
	config := showConfig{
		Configs: []projectConfig{
			{ID: "a", RootDir: root, DisplayName: json.RawMessage(`{"name":"named","color":"white"}`)},
			{ID: "b", RootDir: root},
			{ID: "c", RootDir: root},
		},
		GlobalConfig: map[string]json.RawMessage{
			"rootDir":     mustJestJSON(t, root),
			"testTimeout": json.RawMessage(`1234`),
			"filter":      mustJestJSON(t, filepath.Join(root, "filter.cjs")),
			"skipFilter":  json.RawMessage(`true`),
			"projects":    mustJestJSON(t, []any{map[string]any{"displayName": "named"}, map[string]any{"testMatch": []string{"**/b.test.js"}, "transform": map[string]any{"^.+\\.ts$": "ts-jest"}}, root}),
		},
	}
	projects, err := config.projects(root)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(projects[0].Args, []string{"--selectProjects", "named"}) {
		t.Fatalf("named args = %v", projects[0].Args)
	}
	if projects[1].ID != "b" || projects[2].ID != "c" || projects[1].Name == projects[2].Name {
		t.Fatalf("projects are not distinct: %+v", projects)
	}
	decode := func(p project) []json.RawMessage {
		t.Helper()
		if len(p.Args) != 2 || p.Args[0] != "--config" {
			t.Fatalf("arbitrary project args = %v", p.Args)
		}
		var wrapper struct {
			Projects    []json.RawMessage `json:"projects"`
			TestTimeout int               `json:"testTimeout"`
			Filter      string            `json:"filter"`
			SkipFilter  bool              `json:"skipFilter"`
		}
		if err := json.Unmarshal([]byte(p.Args[1]), &wrapper); err != nil {
			t.Fatal(err)
		}
		if len(wrapper.Projects) != 1 || wrapper.TestTimeout != 1234 || wrapper.Filter != filepath.Join(root, "filter.cjs") || !wrapper.SkipFilter {
			t.Fatalf("wrapper did not preserve settings or isolate project: %+v", wrapper)
		}
		return wrapper.Projects
	}
	var inline struct {
		RootDir   string            `json:"rootDir"`
		TestMatch []string          `json:"testMatch"`
		Transform map[string]string `json:"transform"`
	}
	if err := json.Unmarshal(decode(projects[1])[0], &inline); err != nil {
		t.Fatal(err)
	}
	if inline.RootDir != root || !reflect.DeepEqual(inline.TestMatch, []string{"**/b.test.js"}) || inline.Transform[`^.+\.ts$`] != "ts-jest" {
		t.Fatalf("isolated configuration changed: %+v", inline)
	}
	var path string
	if err := json.Unmarshal(decode(projects[2])[0], &path); err != nil || path != filepath.Join(root, "jest.config.cjs") {
		t.Fatalf("cwd project config = %q, %v", path, err)
	}
}

func TestMaterializeJestConfig(t *testing.T) {
	const wrapper = `{"rootDir":"/project","projects":["/project/child"]}`
	args := []string{"--listTests", "--config", wrapper}
	actual, cleanup, err := materializeJestConfig(args)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if args[2] != wrapper || actual[0] != args[0] || actual[1] != args[1] || actual[2] == wrapper {
		t.Fatalf("materialized args = %v, original args = %v", actual, args)
	}
	data, err := os.ReadFile(actual[2])
	if err != nil || string(data) != wrapper {
		t.Fatalf("materialized config = %q, %v", data, err)
	}
	cleanup()
	if _, err := os.Stat(actual[2]); !os.IsNotExist(err) {
		t.Fatalf("config still exists after cleanup: %v", err)
	}
}

func mustJestJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestDiscoverUsesProjectTestListings(t *testing.T) {
	root := t.TempDir()
	shared := filepath.Join(root, "custom suite [1].js")
	onlyA := filepath.Join(root, "first.custom.js")
	config := mustJestJSON(t, showConfig{Configs: []projectConfig{
		{ID: "a", RootDir: root, DisplayName: json.RawMessage(`{"name":"alpha"}`)},
		{ID: "b", RootDir: root, DisplayName: json.RawMessage(`{"name":"beta"}`)},
	}})
	bin := filepath.Join("node_modules", ".bin", "jest")
	script := "#!/bin/sh\ncase \"$*\" in\n" +
		"  *--showConfig*) printf '%s\\n' 'config log {\"configs\":[]}' '" + string(config) + "';;\n" +
		"  *'--selectProjects alpha'*) printf '%s' 'filter log [\"unrelated\"]' '" + string(mustJestJSON(t, []string{shared, onlyA, shared})) + "';;\n" +
		"  *'--selectProjects beta'*) printf '%s\\n' 'config log' '" + string(mustJestJSON(t, []string{shared})) + "';;\n" +
		"  *) echo 'unexpected invocation' >&2; exit 1;;\nesac\n"
	writeJestTestFile(t, root, bin, script)
	if err := os.Chmod(filepath.Join(root, bin), 0755); err != nil {
		t.Fatal(err)
	}
	a := New()
	var nodes []event.Event
	if err := a.Discover(context.Background(), root, func(e event.Event) { nodes = append(nodes, e) }); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		projectNodeID("a"):      "",
		projectNodeID("b"):      "",
		fileNodeID("a", shared): projectNodeID("a"),
		fileNodeID("a", onlyA):  projectNodeID("a"),
		fileNodeID("b", shared): projectNodeID("b"),
	}
	for _, n := range nodes {
		parent, ok := want[n.NodeID]
		if !ok || n.ParentID != parent || n.Type != event.TypeNodeDiscovered {
			t.Fatalf("unexpected node %+v", n)
		}
		delete(want, n.NodeID)
		if n.NodeKind == event.KindFile {
			id, _ := splitNodeID(n.NodeID)
			loc, ok := a.Locate(n.NodeID)
			if !ok || loc.File != id.File || n.Name != filepath.Base(id.File) {
				t.Fatalf("file node does not have authoritative location: %+v, %+v", n, loc)
			}
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing nodes: %v", want)
	}
}

func TestDiscoverUnnamedOverlappingProjects(t *testing.T) {
	if testing.Short() {
		t.Skip("real Jest integration")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node.js not installed")
	}
	modules, err := filepath.Abs(filepath.Join("testdata", "project", "node_modules"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(modules, ".bin", "jest")); err != nil {
		t.Skip("install the Jest integration fixture dependencies first")
	}
	root := t.TempDir()
	if err := os.Symlink(modules, filepath.Join(root, "node_modules")); err != nil {
		t.Fatal(err)
	}
	writeJestTestFile(t, root, "package.json", `{"name":"unnamed-projects","private":true}`)
	writeJestTestFile(t, root, "jest.config.cjs", `module.exports = { projects: [
		{rootDir: __dirname, testMatch: ['<rootDir>/shared.js', '<rootDir>/first.js']},
		{rootDir: __dirname, testMatch: ['<rootDir>/shared.js', '<rootDir>/second.js']},
	] }`)
	for _, file := range []string{"shared.js", "first.js", "second.js"} {
		// Discovery must not load test code.
		writeJestTestFile(t, root, file, `throw new Error('discovery executed a test file');`)
	}
	ctx := context.Background()
	projects, err := resolveProjects(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 2 || projects[0].ID == projects[1].ID {
		t.Fatalf("unexpected projects: %+v", projects)
	}
	byProject := make(map[string][]string)
	if err := New().Discover(ctx, root, func(e event.Event) {
		if e.NodeKind == event.KindFile {
			n, ok := splitNodeID(e.NodeID)
			if !ok {
				t.Errorf("invalid file ID: %q", e.NodeID)
				return
			}
			byProject[n.Project] = append(byProject[n.Project], filepath.Base(n.File))
		}
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(byProject[projects[0].ID], ",") != "first.js,shared.js" || strings.Join(byProject[projects[1].ID], ",") != "second.js,shared.js" {
		t.Fatalf("wrong isolated project listings: %+v", byProject)
	}
}

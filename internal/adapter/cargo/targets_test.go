package cargo

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

func TestCollectTargets(t *testing.T) {
	root := t.TempDir()
	host := "aarch64-apple-darwin"
	targetDir := filepath.Join(root, "target")
	pkgdir := filepath.Join(root, "member")
	lib := metadataTarget{Kind: []string{"rlib", "cdylib"}, Name: "shared", Doctest: true, SrcPath: filepath.Join(pkgdir, "src", "lib.rs")}
	bin := metadataTarget{Kind: []string{"bin"}, Name: "shared", SrcPath: filepath.Join(pkgdir, "src", "main.rs")}
	integration := metadataTarget{Kind: []string{"test"}, Name: "shared", SrcPath: filepath.Join(pkgdir, "tests", "shared.rs")}
	custom := metadataTarget{Kind: []string{"test"}, Name: "custom", SrcPath: filepath.Join(pkgdir, "tests", "custom.rs")}
	macro := metadataTarget{Kind: []string{"proc-macro"}, Name: "macro"}
	gatedDoc := metadataTarget{Kind: []string{"lib"}, Name: "gated", Doctest: true, RequiredFeatures: []string{"extra"}}
	docOnly := metadataTarget{Kind: []string{"lib"}, Name: "docs", Doctest: true}
	metadata := cargoMetadata{
		WorkspaceRoot:    root,
		TargetDirectory:  targetDir,
		WorkspaceMembers: []string{"macro", "member", "gated", "docs"},
		Packages: []metadataPackage{
			{ID: "macro", Name: "macro", Targets: []metadataTarget{macro}},
			{ID: "member", Name: "member", ManifestPath: filepath.Join(pkgdir, "Cargo.toml"), Targets: []metadataTarget{lib, bin, integration, custom}},
			{ID: "gated", Name: "gated", Targets: []metadataTarget{gatedDoc}},
			{ID: "docs", Name: "docs", Targets: []metadataTarget{docOnly}},
			{ID: "external", Name: "external", Targets: []metadataTarget{lib}},
		},
	}
	_, err := toml.Decode(`
[lib]
harness = false

[[test]]
name = "custom"
harness = false
`, &metadata.Packages[1].manifest)
	if err != nil {
		t.Fatal(err)
	}
	executable := func(name string) string {
		return filepath.Join(targetDir, "debug", "deps", name)
	}
	messages := []compilerMessage{
		testArtifact("member", integration, true, executable("integration-hash")),
		testArtifact("member", integration, true, executable("integration-hash")),
		testArtifact("member", custom, true, executable("custom-hash")),
		testArtifact("member", lib, true, executable("lib-hash")),
		testArtifact("member", bin, true, executable("bin-hash")),
		testArtifact("member", metadataTarget{Kind: []string{"example"}, Name: "not-a-test"}, false, executable("example-hash")),
		testArtifact("member", metadataTarget{Kind: []string{"bench"}, Name: "not-executable"}, true, ""),
		testArtifact("external", lib, true, executable("external-hash")),
		testArtifact("macro", macro, true, executable("macro-hash")),
	}
	messages[0].Features = []string{"z", "a"}
	normalLib := testArtifact("member", lib, false, "")
	normalLib.Features = []string{"doc-extra"}
	messages = append(messages, normalLib)
	packages := workspacePackages(metadata)
	targets, err := collectTargets(metadata, packages, messages, host)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	seen := map[string]bool{}
	for _, target := range targets {
		got = append(got, target.packageName+"/"+target.displayName())
		if seen[target.id()] {
			t.Fatalf("duplicate ID %q", target.id())
		}
		seen[target.id()] = true
		if target.packageID == "member" && (target.packageDir != pkgdir || target.source == "") {
			t.Errorf("missing source info: %+v", target)
		}
		if target.workspaceRoot != root {
			t.Errorf("missing workspace root: %+v", target)
		}
	}
	want := []string{"docs/doc docs", "macro/lib macro", "member/bin shared", "member/doc shared", "member/test shared"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("targets = %v, want %v", got, want)
	}
	for i, wantExecutable := range []string{"", executable("macro-hash"), executable("bin-hash"), "", executable("integration-hash")} {
		wantRunner := ""
		if wantExecutable != "" {
			wantRunner = host
		}
		if targets[i].executable != wantExecutable || targets[i].runnerTarget != wantRunner {
			t.Errorf("target %s executable/runner = %q/%q, want %q/%q", targets[i].id(), targets[i].executable, targets[i].runnerTarget, wantExecutable, wantRunner)
		}
	}

	// An enabled doctest required feature can be seen in a non-test artifact.
	featureArtifact := testArtifact("gated", gatedDoc, false, "")
	featureArtifact.Features = []string{"extra"}
	targets, err = collectTargets(metadata, packages, append(messages, featureArtifact), host)
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != len(want)+1 || targets[1].packageName != "gated" || targets[1].kind != "doc" {
		t.Fatalf("enabled doctest missing: %+v", targets)
	}
}

func testArtifact(id string, target metadataTarget, test bool, executable string) compilerMessage {
	msg := compilerMessage{Reason: "compiler-artifact", PackageID: id, Target: target}
	msg.Profile.Test = test
	if executable != "" {
		msg.Executable = &executable
	}
	return msg
}

func TestExecutableRunnerTarget(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "target")
	host := "x86_64-unknown-linux-gnu"
	for _, tc := range []struct {
		name, executable, wantError string
	}{
		{"default host", filepath.Join(dir, "debug", "deps", "binary"), ""},
		{"explicit host", filepath.Join(dir, host, "debug", "deps", "binary"), ""},
		{"example", filepath.Join(dir, "debug", "examples", "binary"), ""},
		{"build output", filepath.Join(dir, "debug", "build", "pkg", "hash", "out", "binary"), ""},
		{"explicit host build output", filepath.Join(dir, host, "debug", "build", "pkg", "hash", "out", "binary"), ""},
		{"cross build output", filepath.Join(dir, "wasm32-unknown-unknown", "debug", "build", "pkg", "hash", "out", "binary"), "cross-target testing is unsupported"},
		{"cross", filepath.Join(dir, "wasm32-unknown-unknown", "debug", "deps", "binary"), "cross-target testing is unsupported"},
		{"unknown custom target", filepath.Join(dir, "custom-host", "debug", "deps", "binary"), "cross-target testing is unsupported"},
		{"unknown layout", filepath.Join(dir, "build", "binary"), "unsupported Cargo test executable path"},
		{"outside target", filepath.Join(dir, "..", "elsewhere", "debug", "deps", "binary"), "unsupported Cargo test executable path"},
		{"relative", filepath.Join("debug", "deps", "binary"), "unsupported Cargo test executable path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := executableRunnerTarget(dir, tc.executable, host)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("error = %v, want %q", err, tc.wantError)
				}
			} else if err != nil || got != host {
				t.Fatalf("runner target = %q, %v; want %q", got, err, host)
			}
		})
	}
}

func TestCollectTargetsRejectsAmbiguousExecutables(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "target")
	host := "x86_64-unknown-linux-gnu"
	lib := metadataTarget{Kind: []string{"lib"}, Name: "foo"}
	custom := metadataTarget{Kind: []string{"test"}, Name: "custom"}
	metadata := cargoMetadata{
		TargetDirectory:  dir,
		WorkspaceMembers: []string{"foo"},
		Packages:         []metadataPackage{{ID: "foo", Name: "foo", Targets: []metadataTarget{lib, custom}}},
	}
	_, err := toml.Decode(`
[[test]]
name = "custom"
harness = false
`, &metadata.Packages[0].manifest)
	if err != nil {
		t.Fatal(err)
	}
	packages := workspacePackages(metadata)
	executable := filepath.Join(dir, "debug", "deps", "foo-hash")
	artifact := testArtifact("foo", lib, true, executable)
	for _, tc := range []struct {
		name      string
		artifact  compilerMessage
		wantError string
	}{
		{"distinct artifact for same target", testArtifact("foo", lib, true, filepath.Join(dir, "debug", "deps", "foo-other")), "multiple test executables"},
		{"shared executable with custom harness", testArtifact("foo", custom, true, executable), "belongs to both"},
		{"cross-target custom harness", testArtifact("foo", custom, true, filepath.Join(dir, "wasm32-unknown-unknown", "debug", "deps", "custom-hash")), "cross-target testing is unsupported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collectTargets(metadata, packages, []compilerMessage{artifact, tc.artifact}, host)
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("error = %v, want %q", err, tc.wantError)
			}
		})
	}
}

func TestCustomHarnessPathAndName(t *testing.T) {
	root := t.TempDir()
	pkg := metadataPackage{ManifestPath: filepath.Join(root, "Cargo.toml")}
	_, err := toml.Decode(`
[[example]]
name = "custom"
path = "examples/shared.rs"
harness = false

[[bench]]
path = "benches/custom.rs"
harness = false

[[bin]]
name = "normal"
harness = true
`, &pkg.manifest)
	if err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(root, "examples", "shared.rs")
	for _, tc := range []struct {
		kind, name, path string
		want             bool
	}{
		{"example", "custom", shared, true},
		{"example", "other", shared, false},
		{"bench", "custom", filepath.Join(root, "benches", "custom.rs"), true},
		{"bin", "normal", "", false},
		{"lib", "default", "", false},
	} {
		if got := pkg.customHarness(tc.kind, metadataTarget{Name: tc.name, SrcPath: tc.path}); got != tc.want {
			t.Errorf("customHarness(%s %s) = %t, want %t", tc.kind, tc.name, got, tc.want)
		}
	}
}

func TestTargetIDs(t *testing.T) {
	for _, kind := range []string{"lib", "doc", "test", "bin", "example", "bench"} {
		target := target{packageID: "foo 1.0.0 (path+file:///a::b)", packageName: "foo", kind: kind, name: "target"}
		if strings.Contains(target.packageNodeID(), "::") || strings.Count(target.id(), "::") != 1 {
			t.Errorf("unescaped package ID: %s", target.id())
		}
	}
}

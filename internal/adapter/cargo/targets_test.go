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
	pkgdir := filepath.Join(root, "member")
	lib := metadataTarget{Kind: []string{"rlib", "cdylib"}, Name: "shared", Doctest: true, SrcPath: filepath.Join(pkgdir, "src", "lib.rs")}
	bin := metadataTarget{Kind: []string{"bin"}, Name: "shared", SrcPath: filepath.Join(pkgdir, "src", "main.rs")}
	integration := metadataTarget{Kind: []string{"test"}, Name: "shared", SrcPath: filepath.Join(pkgdir, "tests", "shared.rs")}
	custom := metadataTarget{Kind: []string{"test"}, Name: "custom", SrcPath: filepath.Join(pkgdir, "tests", "custom.rs")}
	macro := metadataTarget{Kind: []string{"proc-macro"}, Name: "macro"}
	gatedDoc := metadataTarget{Kind: []string{"lib"}, Name: "gated", Doctest: true, RequiredFeatures: []string{"extra"}}
	metadata := cargoMetadata{
		WorkspaceMembers: []string{"macro", "member", "gated"},
		Packages: []metadataPackage{
			{ID: "macro", Name: "macro", Targets: []metadataTarget{macro}},
			{ID: "member", Name: "member", ManifestPath: filepath.Join(pkgdir, "Cargo.toml"), Targets: []metadataTarget{lib, bin, integration, custom}},
			{ID: "gated", Name: "gated", Targets: []metadataTarget{gatedDoc}},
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
	executable := "test-binary"
	artifact := func(id string, target metadataTarget, test bool, exec *string) compilerMessage {
		msg := compilerMessage{Reason: "compiler-artifact", PackageID: id, Target: target, Executable: exec}
		msg.Profile.Test = test
		return msg
	}
	messages := []compilerMessage{
		artifact("member", integration, true, &executable),
		artifact("member", integration, true, &executable),
		artifact("member", custom, true, &executable),
		artifact("member", lib, true, &executable),
		artifact("member", bin, true, &executable),
		artifact("member", metadataTarget{Kind: []string{"example"}, Name: "not-a-test"}, false, &executable),
		artifact("member", metadataTarget{Kind: []string{"bench"}, Name: "not-executable"}, true, nil),
		artifact("external", lib, true, &executable),
		artifact("macro", macro, true, &executable),
	}
	messages[0].Features = []string{"z", "a"}
	normalLib := artifact("member", lib, false, nil)
	normalLib.Features = []string{"doc-extra"}
	messages = append(messages, normalLib)
	packages := workspacePackages(metadata)
	targets := collectTargets(packages, messages)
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
	}
	want := []string{"macro/lib macro", "member/bin shared", "member/doc shared", "member/test shared"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("targets = %v, want %v", got, want)
	}
	if got := targets[2].args(); !reflect.DeepEqual(got, []string{"-p", "member", "--doc", "--features", "doc-extra"}) {
		t.Errorf("doc args not using lib artifact features: %v", got)
	}
	if got := targets[3].args(); !reflect.DeepEqual(got, []string{"-p", "member", "--test", "shared", "--features", "a,z"}) {
		t.Errorf("test args not using test artifact features: %v", got)
	}

	// An enabled doctest required feature can be seen in a non-test artifact.
	featureArtifact := artifact("gated", gatedDoc, false, nil)
	featureArtifact.Features = []string{"extra"}
	targets = collectTargets(packages, append(messages, featureArtifact))
	if len(targets) != len(want)+1 || targets[0].packageName != "gated" || targets[0].kind != "doc" {
		t.Fatalf("enabled doctest missing: %+v", targets)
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

func TestTargetIDsAndArgs(t *testing.T) {
	for _, tc := range []struct {
		kind string
		want []string
	}{
		{"lib", []string{"-p", "foo", "--lib"}},
		{"doc", []string{"-p", "foo", "--doc"}},
		{"test", []string{"-p", "foo", "--test", "target"}},
		{"bin", []string{"-p", "foo", "--bin", "target"}},
		{"example", []string{"-p", "foo", "--example", "target"}},
		{"bench", []string{"-p", "foo", "--bench", "target"}},
	} {
		target := target{packageID: "foo 1.0.0 (path+file:///a::b)", packageName: "foo", kind: tc.kind, name: "target"}
		if got := target.args(); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("args(%s) = %v, want %v", tc.kind, got, tc.want)
		}
		if strings.Contains(target.packageNodeID(), "::") || strings.Count(target.id(), "::") != 1 {
			t.Errorf("unescaped package ID: %s", target.id())
		}
	}
}

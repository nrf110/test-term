package cargo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
)

func TestCargoWorkspace(t *testing.T) {
	if _, err := exec.LookPath("cargo"); err != nil {
		t.Skip("Cargo is not installed")
	}
	// Cargo invokes the test executable as its runner helper. Avoid the race
	// runtime's default one-second shutdown delay in each helper process.
	t.Setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	root := t.TempDir()
	files := map[string]string{
		"Cargo.toml": `[workspace]
resolver = "1"
members = ["alpha", "beta"]
exclude = ["bridge", "shared"]
`,
		"alpha/Cargo.toml": `[package]
name = "alpha"
version = "0.1.0"
edition = "2021"
[dependencies]
bridge = { path = "../bridge" }
[[test]]
name = "custom"
harness = false
`,
		"alpha/src/lib.rs": `/// Example.
/// ` + "```" + `
/// assert!(bridge::enabled());
/// ` + "```" + `
pub fn example() {}
#[cfg(test)]
mod tests {
    #[test]
    fn same() { assert_eq!(1, 2, "intentional failure"); }
    #[test]
    fn same_extra() { assert!(bridge::enabled()); }
    #[test]
    #[ignore = "slow"]
    fn ignored() { panic!("ignored test executed"); }
}
`,
		"alpha/tests/integration.rs": `#[test]
fn same() {}`,
		"alpha/tests/custom.rs": `fn main() { panic!("custom harness must not run"); }`,
		"beta/Cargo.toml": `[package]
name = "beta"
version = "0.1.0"
edition = "2024"
[dependencies]
shared = { path = "../shared", features = ["workspace-only"] }
[features]
default = ["beta-only"]
beta-only = []
`,
		"beta/src/lib.rs": `/// ` + "```" + `
/// assert_eq!(3, 3);
/// ` + "```" + `
/// ` + "```compile_fail" + `
/// let x: i32 = "not an integer";
/// ` + "```" + `
pub fn mixed_docs() {}
#[cfg(test)]
mod tests {
    #[test]
    #[cfg(feature = "beta-only")]
    fn same() {}
}
`,
		"bridge/Cargo.toml": `[package]
name = "bridge"
version = "0.1.0"
edition = "2021"
[dependencies]
shared = { path = "../shared" }
`,
		"bridge/src/lib.rs": `pub fn enabled() -> bool { shared::enabled() }`,
		"shared/Cargo.toml": `[package]
name = "shared"
version = "0.1.0"
edition = "2021"
[features]
workspace-only = []
`,
		"shared/src/lib.rs": `#[cfg(feature = "workspace-only")]
pub fn enabled() -> bool { true }`,
	}
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	a := New()
	if detection, ok := a.Detect(filepath.Join(root, "alpha", "src")); !ok || detection.RootDir != filepath.Join(root, "alpha") {
		t.Fatalf("nested detection = %+v, %v", detection, ok)
	}
	session := engine.New()
	var discovered []event.Event
	if err := a.Discover(ctx, root, func(e event.Event) {
		session.Apply(e)
		if e.Type == event.TypeNodeDiscovered && e.NodeKind == event.KindTest {
			discovered = append(discovered, e)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if len(discovered) != 8 {
		t.Fatalf("discovered %d tests, want 8: %+v", len(discovered), discovered)
	}
	var failingID, ignoredID, docID, compileFailID string
	for _, e := range discovered {
		if e.Location != nil && strings.HasSuffix(filepath.ToSlash(e.Location.File), "/alpha/src/lib.rs") {
			switch e.Name {
			case "tests::same":
				failingID = e.NodeID
			case "tests::ignored":
				ignoredID = e.NodeID
			}
		}
		if strings.Contains(e.Name, "example (line ") {
			docID = e.NodeID
			if e.Location == nil || e.Location.Line == 0 || !strings.HasSuffix(filepath.ToSlash(e.Location.File), "/alpha/src/lib.rs") {
				t.Fatalf("doctest missing location: %+v", e)
			}
			if _, err := os.Stat(e.Location.File); err != nil {
				t.Fatalf("doctest location does not exist: %v", err)
			}
		}
		if strings.Contains(e.Name, "mixed_docs (line 4)") {
			compileFailID = e.NodeID
		}
	}
	if failingID == "" || ignoredID == "" || docID == "" || compileFailID == "" {
		t.Fatalf("missing test identity: fail=%q ignored=%q doc=%q compile-fail=%q", failingID, ignoredID, docID, compileFailID)
	}
	if err := a.Run(ctx, root, adapter.Selection{}, session.Apply); err != nil {
		t.Fatal(err)
	}
	if summary := session.Summary(); summary.Passed != 6 || summary.Failed != 1 || summary.Skipped != 1 || summary.Errored != 0 {
		t.Fatalf("unexpected results: %+v", summary)
	}
	failure := session.Get(failingID)
	if failure.Failure == nil || !strings.Contains(failure.Failure.Message, "intentional failure") {
		t.Fatalf("missing panic details: %+v", failure)
	}
	loc, ok := a.Locate(failingID)
	if !ok || loc.Line != 9 {
		t.Fatalf("failure location = %+v, %v", loc, ok)
	}
	got, err := os.Stat(loc.File)
	if err != nil {
		t.Fatalf("panic location does not exist: %v", err)
	}
	want, err := os.Stat(filepath.Join(root, "alpha", "src", "lib.rs"))
	if err != nil || !os.SameFile(got, want) {
		t.Fatalf("panic location points to %q, want alpha/src/lib.rs", loc.File)
	}
	for _, id := range []string{failingID, ignoredID, docID, compileFailID} {
		finished := make(map[string]int)
		if err := a.Run(ctx, root, adapter.Selection{NodeIDs: []string{id}}, func(e event.Event) {
			if e.Type == event.TypeNodeFinished && e.NodeID != runtimeID {
				finished[e.NodeID]++
			}
		}); err != nil {
			t.Fatal(err)
		}
		if len(finished) != 1 || finished[id] == 0 {
			t.Fatalf("exact selection %q ran %+v", id, finished)
		}
	}
	// The engine expands a selected target to its two documentation leaves.
	// Both should execute as a single whole-target invocation.
	docTarget := session.Get(compileFailID).ParentID
	selected := session.Resolve(engine.Selection{Nodes: []string{docTarget}})
	if len(selected) != 2 {
		t.Fatalf("documentation selection = %v, want two tests", selected)
	}
	finished := make(map[string]bool)
	if err := a.Run(ctx, root, adapter.Selection{NodeIDs: selected}, func(e event.Event) {
		if e.Type == event.TypeNodeFinished && e.NodeID != runtimeID {
			finished[e.NodeID] = true
		}
	}); err != nil {
		t.Fatal(err)
	}
	if len(finished) != len(selected) || !finished[selected[0]] || !finished[selected[1]] {
		t.Fatalf("documentation target selection ran %v, want %v", finished, selected)
	}
}

func TestPlanRunsCompleteTargetLeaves(t *testing.T) {
	docs := listedTarget{
		target: target{packageID: "package", packageName: "package", kind: "doc", name: "package"},
		tests: map[string]event.Location{
			"first":  {},
			"second": {},
		},
	}
	ids := []string{testID(docs.target, "first"), testID(docs.target, "second")}
	for _, selection := range []struct {
		ids  []string
		name string
	}{
		{ids, ""},
		{ids[:1], "first"},
		{[]string{docs.id()}, ""},
	} {
		runs, err := planRuns([]listedTarget{docs}, adapter.Selection{NodeIDs: selection.ids})
		if err != nil || len(runs) != 1 || runs[0].name != selection.name {
			t.Fatalf("selection %v planned %+v, %v; want one invocation for %q", selection.ids, runs, err, selection.name)
		}
	}
}

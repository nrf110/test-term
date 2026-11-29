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
	root := t.TempDir()
	files := map[string]string{
		"Cargo.toml": `[workspace]
resolver = "2"
members = ["alpha", "beta"]
`,
		"alpha/Cargo.toml": `[package]
name = "alpha"
version = "0.1.0"
edition = "2021"
[[test]]
name = "custom"
harness = false
`,
		"alpha/src/lib.rs": `/// Example.
/// ` + "```" + `
/// assert_eq!(2 + 2, 4);
/// ` + "```" + `
pub fn example() {}
#[cfg(test)]
mod tests {
    #[test]
    fn same() { assert_eq!(1, 2, "intentional failure"); }
    #[test]
    fn same_extra() {}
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
    fn same() {}
}
`,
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
	if loc, ok := a.Locate(failingID); !ok || filepath.Base(loc.File) != "lib.rs" || loc.Line != 9 {
		t.Fatalf("failure location = %+v, %v", loc, ok)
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
}

package cargo

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nrf110/test-term/internal/event"
)

func TestListedTests(t *testing.T) {
	locs, err := listedTests(target{}, "one::pass: test\r\nbench: benchmark\r\n\r\n1 test, 1 benchmark\r\n")
	want := map[string]event.Location{"one::pass": {}, "bench": {}}
	if err != nil || !reflect.DeepEqual(locs, want) {
		t.Fatalf("listedTests = %v, %v; want %v", locs, err, want)
	}
	locs, err = listedTests(target{}, "0 tests, 0 benchmarks\n")
	if err != nil || len(locs) != 0 {
		t.Fatalf("empty list = %v, %v", locs, err)
	}
	for _, output := range []string{
		"", "one: test\n", "arbitrary custom harness output\n",
		"one: test\n2 tests, 0 benchmarks\n",
		"one: test\none: test\n2 tests, 0 benchmarks\n",
		"one: test\n0 tests, 1 benchmark\n",
		"0 tests, 0 benchmarks\nextra output\n",
	} {
		if _, err := listedTests(target{}, output); err == nil {
			t.Errorf("accepted malformed list %q", output)
		}
	}
}

func TestListedDoctestLocations(t *testing.T) {
	dir := t.TempDir()
	abs := filepath.Join(dir, "examples - other: name.rs")
	first := "src/lib.rs - (line 2)"
	second := abs + " - example::method (line 15)"
	locs, err := listedTests(target{kind: "doc", packageDir: dir}, first+": test\n"+second+": test\n2 tests, 0 benchmarks\n")
	want := map[string]event.Location{
		first:  {File: filepath.Join(dir, "src", "lib.rs"), Line: 2},
		second: {File: abs, Line: 15},
	}
	if err != nil || !reflect.DeepEqual(locs, want) {
		t.Fatalf("listedTests = %v, %v; want %v", locs, err, want)
	}
	locs, err = listedTests(target{kind: "doc", packageDir: dir}, first+": test\n1 test, 0 benchmarks\n"+second+": test\n1 test, 0 benchmarks\nall doctests ran in 0.25s; merged doctests compilation took 0.20s\n")
	if err != nil || !reflect.DeepEqual(locs, want) {
		t.Fatalf("listed doctest groups with timing = %v, %v; want %v", locs, err, want)
	}
	if loc := doctestLocation(target{packageDir: dir}, "unrecognized (line 5)"); loc != (event.Location{}) {
		t.Errorf("unrecognized doctest location = %v", loc)
	}
}

func writeRustSource(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#[test] fn example() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestNativeSourcePath(t *testing.T) {
	root := t.TempDir()
	member := filepath.Join(root, "member")
	rootSource := filepath.Join(root, "src", "lib.rs")
	memberSource := filepath.Join(member, "src", "lib.rs")
	packageSource := filepath.Join(member, "src", "other.rs")
	for _, path := range []string{rootSource, memberSource, packageSource} {
		writeRustSource(t, path)
	}
	tgt := target{kind: "lib", workspaceRoot: root, packageDir: member}
	for _, tc := range []struct {
		path string
		want string
	}{
		{"member/src/lib.rs", memberSource},
		{"src/lib.rs", rootSource},
		{"src/other.rs", packageSource},
		{memberSource, memberSource},
	} {
		if got := nativeSourcePath(tgt, tc.path); got != tc.want {
			t.Errorf("nativeSourcePath(%q) = %q; want %q", tc.path, got, tc.want)
		}
	}
}

func TestListedRustLocations(t *testing.T) {
	dir := t.TempDir()
	rootSource := `#[cfg(test)] mod tests {
    #[test]
    fn pass() {}
    // #[test] fn pass() {}
    /* outer /* nested */ #[test] fn pass() {} */
    const TEXT: &str = r#"
        #[test] fn pass() {}
    "#;
    macro_rules! generate { () => { #[test] fn pass() {} } }
    #[test] fn first_branch() {}
    #[cfg(not(test))] #[test] fn first_branch() {}
    mod nested {
        #[test] fn pass() {}
    }
}
#[cfg(test)] mod more;
#[cfg(test)] #[path = "other.rs"] mod overridden;
`
	moreSource := `mod deep;
#[test] pub(crate) fn external() {}
`
	deepSource := "#[test]\nfn further() {}\n"
	files := map[string]string{
		"src/lib.rs":           rootSource,
		"src/more.rs":          moreSource,
		"src/more/deep/mod.rs": deepSource,
		"src/main.rs":          "#[test] fn unrelated() {}\n",
		"src/overridden.rs":    "#[test] fn wrong() {}\n",
		"src/other.rs":         "#[test] fn wrong() {}\n",
	}
	for path, contents := range files {
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	root := filepath.Join(dir, "src/lib.rs")
	want := map[string]event.Location{
		"tests::pass":           {File: root, Line: 3},
		"tests::nested::pass":   {File: root, Line: 13},
		"more::external":        {File: filepath.Join(dir, "src/more.rs"), Line: 2},
		"more::deep::further":   {File: filepath.Join(dir, "src/more/deep/mod.rs"), Line: 2},
		"tests::first_branch":   {},
		"unrelated":             {},
		"overridden::wrong":     {},
		"tests::generated_test": {},
	}
	var list strings.Builder
	for name := range want {
		list.WriteString(name + ": test\n")
	}
	list.WriteString("8 tests, 0 benchmarks\n")
	locs, err := listedTests(target{kind: "lib", source: root, packageDir: dir}, list.String())
	if err != nil || !reflect.DeepEqual(locs, want) {
		t.Fatalf("listedTests = %+v, %v; want %+v", locs, err, want)
	}
}

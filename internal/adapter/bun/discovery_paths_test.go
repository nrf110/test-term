package bun

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
)

func TestBunUnrelatedCyclicLinks(t *testing.T) {
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{
		"package.json":   "{}",
		"actual.test.ts": "import {test} from 'bun:test'; test('actual', () => {});",
	})
	for name, target := range map[string]string{"a": "b", "b": "a"} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	a := New()
	if detection, ok := a.Detect(root); !ok || detection.RootDir != root {
		t.Fatalf("unrelated links hid native import evidence: %+v, %v", detection, ok)
	}
	var nodes []event.Event
	if err := a.Discover(context.Background(), root, func(e event.Event) { nodes = append(nodes, e) }); err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 || nodes[0].NodeID != "bun:actual.test.ts" {
		t.Fatalf("unrelated links changed discovered tests: %+v", nodes)
	}

	// A link that is itself a test candidate must still surface its access error.
	if err := os.Symlink("a", filepath.Join(root, "broken.test.ts")); err != nil {
		t.Fatal(err)
	}
	if err := a.Discover(context.Background(), root, func(event.Event) {}); !errors.Is(err, syscall.ELOOP) {
		t.Fatalf("cyclic test link error = %v; want ELOOP", err)
	}
	if err := walkTestFiles(context.Background(), filepath.Join(root, "a"), func(string) error { return nil }); !errors.Is(err, syscall.ELOOP) {
		t.Fatalf("explicit cyclic walk root error = %v; want ELOOP", err)
	}
}

func TestBunCyclicTestLinkDoesNotHideNativeSibling(t *testing.T) {
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{
		"package.json": "{}",
		"z.test.ts":    "import {test} from 'bun:test'; test('actual', () => {});",
	})
	if err := os.Symlink("a.test.ts", filepath.Join(root, "a.test.ts")); err != nil {
		t.Fatal(err)
	}
	a := New()
	detection, ok := a.Detect(root)
	if !ok || detection.RootDir != root {
		t.Fatalf("cyclic test link hid later native import: %+v, %v", detection, ok)
	}
	var nodes []event.Event
	err := a.Discover(context.Background(), root, func(e event.Event) { nodes = append(nodes, e) })
	if !errors.Is(err, syscall.ELOOP) {
		t.Fatalf("cyclic test link discovery error = %v; want ELOOP", err)
	}
	wantFile, err := canonicalPath(filepath.Join(root, "z.test.ts"))
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 || nodes[0].NodeID != "bun:z.test.ts" || nodes[0].NodeKind != event.KindFile ||
		nodes[0].Location == nil || nodes[0].Location.File != wantFile {
		t.Fatalf("cyclic test link hid valid discovered sibling: %+v", nodes)
	}
	if loc, ok := a.Locate("bun:z.test.ts"); !ok || loc.File != wantFile {
		t.Fatalf("valid sibling Locate = %+v, %v; want %q", loc, ok, wantFile)
	}
}

func TestBunDanglingTestLinkDoesNotHideNativeSibling(t *testing.T) {
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{
		"package.json": "{}",
		"z.test.ts":    "import {test} from 'bun:test'; test('actual', () => {});",
	})
	if err := os.Symlink("missing.ts", filepath.Join(root, "a.test.ts")); err != nil {
		t.Fatal(err)
	}
	a := New()
	if detection, ok := a.Detect(root); !ok || detection.RootDir != root {
		t.Fatalf("dangling test link hid native sibling: %+v, %v", detection, ok)
	}
	var nodes []event.Event
	if err := a.Discover(context.Background(), root, func(e event.Event) { nodes = append(nodes, e) }); err != nil {
		t.Fatal(err)
	}
	wantFile := identityPath(filepath.Join(root, "z.test.ts"))
	if len(nodes) != 1 || nodes[0].NodeID != "bun:z.test.ts" || nodes[0].Location == nil || nodes[0].Location.File != wantFile {
		t.Fatalf("dangling link changed discovered tests: %+v", nodes)
	}
	if loc, ok := a.Locate("bun:z.test.ts"); !ok || loc.File != wantFile {
		t.Fatalf("valid sibling Locate = %+v, %v; want %q", loc, ok, wantFile)
	}
	if loc, ok := a.Locate("bun:a.test.ts"); ok {
		t.Fatalf("dangling link was registered with Locate: %+v", loc)
	}
	writeBunFiles(t, root, map[string]string{"bunfig.toml": "[test]\nroot = 'a.test.ts'\n"})
	if err := New().Discover(context.Background(), root, func(event.Event) {
		t.Error("dangling configured test root emitted a node")
	}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dangling configured test root error = %v; want ErrNotExist", err)
	}
}

func TestBunSymlinkParentComponents(t *testing.T) {
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{
		"actual/dir/placeholder": "",
		"actual/source.js":       "physical source",
		"source.js":              "unrelated source",
	})
	if err := os.Symlink(filepath.Join("actual", "dir"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	canonical, err := canonicalPath(root)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(canonical, "actual", "source.js")
	relative := "link" + string(filepath.Separator) + ".." + string(filepath.Separator) + "source.js"
	absolute := root + string(filepath.Separator) + relative
	fileURL := (&url.URL{Scheme: "file", Path: filepath.ToSlash(absolute)}).String()
	for _, source := range []string{relative, absolute, fileURL} {
		id, file, err := fileIdentity(root, source)
		if err != nil || id != "bun:actual/source.js" || file != want {
			t.Errorf("source %q resolved to %q at %q, %v; want actual/source.js at %q", source, id, file, err, want)
		}
		if !strings.HasPrefix(source, "file:") {
			file, err := junitFileIdentity(root, source)
			if err != nil || file != want {
				t.Errorf("JUnit source %q resolved to %q, %v; want %q", source, file, err, want)
			}
		}
	}

	// The root can also contain symlink-sensitive components, including when
	// supplied relative to the working directory.
	t.Chdir(root)
	for _, projectRoot := range []string{"link/..", root + "/link/.."} {
		id, file, err := fileIdentity(projectRoot, "source.js")
		if err != nil || id != "bun:source.js" || file != want {
			t.Errorf("root %q resolved to %q at %q, %v; want source.js at %q", projectRoot, id, file, err, want)
		}
	}
}

func TestDiscoverBunSymlinkParentConfiguredRoot(t *testing.T) {
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{
		"bunfig.toml":         "[test]\nroot = 'link/..'\n",
		"actual/dir/keep":     "",
		"actual/real.test.ts": "import 'bun:test';",
		"unrelated.test.ts":   "import 'bun:test';",
	})
	if err := os.Symlink(filepath.Join("actual", "dir"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	var nodes []event.Event
	if err := New().Discover(context.Background(), root, func(e event.Event) { nodes = append(nodes, e) }); err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 || nodes[0].NodeID != "bun:actual/real.test.ts" {
		t.Fatalf("configured root followed lexical rather than filesystem parents: %+v", nodes)
	}
}

func TestRealBunSymlinkParentSourceURL(t *testing.T) {
	requireBun(t)
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{
		"package.json":     bunScriptPackage(t, "bun test"),
		"actual/dir/keep":  "",
		"actual/source.js": "physical source",
		"source.js":        "unrelated source",
		"other.test.js":    "const {test} = require('bun:test'); test('other entrypoint', () => {});",
	})
	if err := os.Symlink(filepath.Join("actual", "dir"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	source := filepath.ToSlash(root) + "/link/../source.js"
	code := "\nglobalThis.__pathTest('symlink source', () => { throw new Error('source path failure'); });\n//# sourceURL=" + source
	entry := "import {test} from 'bun:test';\nglobalThis.__pathTest = test;\neval(" + strconv.Quote(code) + ");\n"
	writeBunFiles(t, root, map[string]string{"entry.test.js": entry})
	canonical, err := canonicalPath(root)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(canonical, "actual", "source.js")
	a, session := New(), engine.New()
	if err := a.Discover(runContext(t), root, session.Apply); err != nil {
		t.Fatal(err)
	}
	for attempt := range 2 {
		selection := adapter.Selection{}
		if attempt > 0 {
			selection.NodeIDs = []string{named(t, session, "symlink source").ID}
		}
		otherRan := false
		emit := func(e event.Event) {
			session.Apply(e)
			if e.Type == event.TypeNodeStarted {
				if node := session.Get(e.NodeID); node != nil && node.Name == "other entrypoint" {
					otherRan = true
				}
			}
		}
		if err := a.Run(runContext(t), root, selection, emit); err != nil {
			t.Fatal(err)
		}
		node := named(t, session, "symlink source")
		if node.Status != event.StatusFail || node.Location == nil || node.Location.File != want {
			t.Fatalf("attempt %d source result = %+v; want failed at %q", attempt, node, want)
		}
		if loc, ok := a.Locate(node.ID); !ok || loc.File != want || loc.Line != 2 {
			t.Fatalf("attempt %d Locate = %+v, %v; want %q:2", attempt, loc, ok, want)
		}
		if node.Failure == nil || len(node.Failure.Frames) == 0 || node.Failure.Frames[0].File != want {
			t.Fatalf("attempt %d failure source = %+v; want %q", attempt, node.Failure, want)
		}
		if otherRan != (attempt == 0) {
			t.Fatalf("attempt %d other entrypoint executed = %v", attempt, otherRan)
		}
	}
}

func TestBunProjectMarkersPreserveSymlinkParents(t *testing.T) {
	cases := []struct {
		name         string
		files        map[string]string
		detected     bool
		suppliedRoot bool
		discover     bool
	}{
		{
			name: "configuration",
			files: map[string]string{
				"base/actual/bunfig.toml":          "[test]\nroot = 'tests'\n",
				"base/actual/tests/wanted.test.ts": "import {test} from 'bun:test'; test('wanted',()=>{});",
				"base/actual/other.test.ts":        "import {test} from 'bun:test'; test('unwanted',()=>{});",
			},
			detected: true, suppliedRoot: true, discover: true,
		},
		{
			name: "package",
			files: map[string]string{
				"base/actual/package.json": bunScriptPackage(t, "bun test"),
			},
			detected: true, suppliedRoot: true,
		},
		{
			name: "nearest non-native boundary",
			files: map[string]string{
				"base/actual/package.json": "{}",
				"package.json":             bunScriptPackage(t, "bun test"),
			},
		},
		{
			name: "do not visit the symlink target child",
			files: map[string]string{
				"base/actual/dir/package.json": bunScriptPackage(t, "bun test"),
			},
		},
		{
			name: "physical ancestor",
			files: map[string]string{
				"base/actual/dir/package.json": "{}",
				"package.json":                 bunScriptPackage(t, "bun test"),
			},
			detected: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, err := canonicalPath(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			writeBunFiles(t, root, map[string]string{
				"package.json":         "{}",
				"base/actual/dir/keep": "",
			})
			writeBunFiles(t, root, tc.files)
			if err := os.Symlink("actual/dir", filepath.Join(root, "base", "link")); err != nil {
				t.Fatal(err)
			}
			t.Chdir(root)
			absolute := joinPath(root, "base/link/..")
			for _, supplied := range []string{absolute, "base/link/.."} {
				a := New()
				detection, detected := a.Detect(supplied)
				wantRoot := root
				if tc.suppliedRoot {
					wantRoot = absolute
				}
				if detected != tc.detected || detected && detection.RootDir != wantRoot {
					t.Fatalf("Detect(%q) = %+v, %v; want root %q, detected=%v", supplied, detection, detected, wantRoot, tc.detected)
				}
				if !tc.discover {
					continue
				}
				var nodes []event.Event
				if err := a.Discover(context.Background(), supplied, func(e event.Event) { nodes = append(nodes, e) }); err != nil {
					t.Fatal(err)
				}
				wantFile := filepath.Join(root, "base", "actual", "tests", "wanted.test.ts")
				if len(nodes) != 1 || nodes[0].NodeID != "bun:tests/wanted.test.ts" || nodes[0].NodeKind != event.KindFile ||
					nodes[0].Location == nil || nodes[0].Location.File != wantFile {
					t.Fatalf("Discover(%q) ignored the physical project's test.root: %+v", supplied, nodes)
				}
			}
		})
	}
}

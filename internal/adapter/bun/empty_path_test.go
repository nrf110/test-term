package bun

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
)

func TestBunMissingReportAllowance(t *testing.T) {
	const suite = `{"method":"TestReporter.found","params":{"id":1,"url":"empty.test.ts","line":1,"name":"empty","type":"describe"}}`
	const test = `{"method":"TestReporter.found","params":{"id":1,"url":"empty.test.ts","line":1,"name":"declared","type":"test"}}`
	cases := []struct {
		name             string
		messages         []string
		readErr          error
		waitErr          error
		waiting          bool
		incomplete       bool
		nextFile         bool
		globalIncomplete bool
		want             bool
	}{
		{name: "no declarations", readErr: os.ErrNotExist, want: true},
		{name: "describe only", messages: []string{suite}, readErr: os.ErrNotExist, want: true},
		{name: "declared but unexecuted test", messages: []string{test}, readErr: os.ErrNotExist, want: true},
		{name: "entrypoint exited before teardown", messages: []string{test}, readErr: os.ErrNotExist, incomplete: true},
		{name: "later entrypoint has not completed", readErr: os.ErrNotExist, nextFile: true},
		{name: "global teardown has not completed", readErr: os.ErrNotExist, globalIncomplete: true},
		{name: "finished test", messages: []string{test, `{"method":"TestReporter.end","params":{"id":1,"status":"pass"}}`}, readErr: os.ErrNotExist},
		{name: "running test", messages: []string{test, `{"method":"TestReporter.start","params":{"id":1}}`}, readErr: os.ErrNotExist},
		{name: "unresolved event", messages: []string{`{"method":"TestReporter.end","params":{"id":1,"status":"pass"}}`}, readErr: os.ErrNotExist},
		{name: "unresolved describe", messages: []string{`{"method":"TestReporter.found","params":{"id":1,"scriptId":"missing","line":1,"name":"empty","type":"describe"}}`}, readErr: os.ErrNotExist},
		{name: "load diagnostic", messages: []string{`{"method":"LifecycleReporter.error","params":{"name":"Error","message":"load failed"}}`}, readErr: os.ErrNotExist},
		{name: "nonzero exit", readErr: os.ErrNotExist, waitErr: errors.New("exit status 1")},
		{name: "process still running", readErr: os.ErrNotExist, waiting: true},
		{name: "permission failure", readErr: os.ErrPermission},
		{name: "existing report", readErr: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newRunParser(t.TempDir(), func(event.Event) {})
			enterFile(t, p, filepath.Join(p.root, "empty.test.ts"))
			p.ownerPrefix = "OWNER:"
			for _, message := range tc.messages {
				if err := p.handle([]byte(message), time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			if !tc.incomplete {
				feed(t, p, time.Now(), ownershipControl(t, p, "\x01"+filepath.Join(p.root, "empty.test.ts")))
			}
			if !tc.globalIncomplete {
				feed(t, p, time.Now(), ownershipControl(t, p, "\x02"))
			}
			if tc.nextFile {
				enterFile(t, p, filepath.Join(p.root, "next.test.ts"))
			}
			r := &inspectorRun{parser: p, waitSeen: !tc.waiting, waitErr: tc.waitErr}
			if got := r.missingReportAllowed(tc.readErr); got != tc.want {
				t.Fatalf("missing report allowed = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBunFilePrefixedRawPathsAndAbsoluteURLs(t *testing.T) {
	root := t.TempDir()
	names := map[string]string{
		"file:case.test.ts":            "bun:file%3Acase.test.ts",
		"file:case%20name.test.ts":     "bun:file%3Acase%2520name.test.ts",
		"file:case with space.test.ts": "bun:file%3Acase with space.test.ts",
	}
	for name, wantID := range names {
		id, abs, err := fileIdentity(root, name)
		canonical, canonicalErr := canonicalPath(root)
		if canonicalErr != nil {
			t.Fatal(canonicalErr)
		}
		if err != nil || id != wantID || abs != filepath.Join(canonical, name) {
			t.Fatalf("raw path %q: id=%q abs=%q err=%v", name, id, abs, err)
		}
	}
	name := "encoded space.test.ts"
	writeBunFiles(t, root, map[string]string{name: ""})
	path := filepath.ToSlash(filepath.Join(root, name))
	if runtime.GOOS == "windows" {
		path = "/" + path
	}
	for _, fileURL := range []string{
		(&url.URL{Scheme: "file", Path: path}).String(),
		"file:" + (&url.URL{Path: path}).EscapedPath(),
		(&url.URL{Scheme: "file", Host: "localhost", Path: path}).String(),
	} {
		id, _, err := fileIdentity(root, fileURL)
		if err != nil || id != "bun:"+name {
			t.Fatalf("absolute URL %q: id=%q err=%v", fileURL, id, err)
		}
	}
	for _, fileURL := range []string{"file://remote/tmp/case.test.ts", "file://localhost", "file:///bad%zz"} {
		if _, _, err := fileIdentity(root, fileURL); err == nil {
			t.Fatalf("invalid or nonlocal URL %q accepted", fileURL)
		}
	}
}

func TestRealBunSuccessfulZeroCases(t *testing.T) {
	requireBun(t)
	for _, tc := range []struct {
		name   string
		source string
	}{
		{name: "import only", source: "import 'bun:test';\n"},
		{name: "describe only", source: "import {describe} from 'bun:test';\ndescribe('empty suite', () => {});\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeBunFiles(t, dir, map[string]string{"empty.test.ts": tc.source})
			a := New()
			s := engine.New()
			ctx := runContext(t)
			if err := a.Discover(ctx, dir, s.Apply); err != nil {
				t.Fatal(err)
			}
			if err := a.Run(ctx, dir, adapter.Selection{}, s.Apply); err != nil {
				t.Fatal(err)
			}
			for _, n := range collectNodes(s) {
				if n.Kind == event.KindTest || n.Status == event.StatusError || n.Status == event.StatusPass || n.Status == event.StatusRunning {
					t.Fatalf("empty run fabricated a result: %+v", n)
				}
			}
		})
	}
}

func TestRealBunRawFilePrefixedFilename(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("colons are not legal Windows filename components")
	}
	requireBun(t)
	dir := t.TempDir()
	const filename = "file:case.test.ts"
	writeBunFiles(t, dir, map[string]string{filename: "import {test, expect} from 'bun:test';\ntest('raw file prefix', () => expect(2 + 2).toBe(4));\n"})
	a := New()
	s := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, dir, s.Apply); err != nil {
		t.Fatal(err)
	}
	selection := adapter.Selection{NodeIDs: []string{"bun:file%3Acase.test.ts"}}
	for range 2 {
		if err := a.Run(ctx, dir, selection, s.Apply); err != nil {
			t.Fatal(err)
		}
		n := named(t, s, "raw file prefix")
		if n.Status != event.StatusPass || s.Get(runtimeID) != nil {
			t.Fatalf("raw filename run failed: test=%+v diagnostic=%+v", n, s.Get(runtimeID))
		}
		loc, ok := a.Locate(n.ID)
		if !ok || filepath.Base(loc.File) != filename || loc.Line != 2 {
			t.Fatalf("raw filename source lost: location=%+v found=%v", loc, ok)
		}
		cases := 0
		for _, node := range collectNodes(s) {
			if node.Kind == event.KindTest {
				cases++
			}
		}
		if cases != 1 {
			t.Fatalf("raw filename produced %d tests, want one", cases)
		}
		selection.NodeIDs = []string{n.ID}
	}
}

func TestRealBunRuntimeDiagnosticKeepsSymlinkedFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("angle brackets are not legal Windows filename components")
	}
	requireBun(t)
	dir := t.TempDir()
	writeBunFiles(t, dir, map[string]string{
		"<bun>": `import {test} from "bun:test"; test("example",()=>{}); throw Error("setup failure");`,
	})
	if err := os.Symlink(filepath.Join(dir, "<bun>"), filepath.Join(dir, "entry.test.ts")); err != nil {
		t.Fatal(err)
	}
	a := New()
	s := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, dir, s.Apply); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(ctx, dir, adapter.Selection{}, s.Apply); err == nil {
		t.Fatal("setup failure was not returned")
	}
	file := s.Get("bun:<bun>")
	diagnostic := s.Get(runtimeID)
	if file == nil || file.Kind != event.KindFile || len(file.Children) != 1 || file.Children[0].Name != "example" {
		t.Fatalf("setup diagnostic replaced the runnable file: %+v", file)
	}
	if diagnostic == nil || diagnostic.Kind != event.KindTest || diagnostic.ParentID != "" || diagnostic.Status != event.StatusError || len(diagnostic.Children) != 0 {
		t.Fatalf("runtime error lost its independent node: %+v", diagnostic)
	}
	if summary := s.Summary(); summary.Errored != 1 {
		t.Fatalf("runtime error disappeared from summary: %+v", summary)
	}
}

func TestRealBunFileCannotImpersonateTestIdentity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("colons are not legal Windows filename components")
	}
	requireBun(t)
	dir := t.TempDir()
	const collision = "a.test.ts::test:foo@2#1"
	const fooID = "bun:a.test.ts::test:foo@2#1"
	const barFileID = "bun:a.test.ts%3A%3Atest%3Afoo@2#1"
	const barID = barFileID + "::test:bar@2#1"
	writeBunFiles(t, dir, map[string]string{
		"a.test.ts": "import {test} from 'bun:test';\ntest('foo',()=>{});\n",
		collision:   "import {test} from 'bun:test';\ntest('bar',()=>{});\n",
	})
	if err := os.Symlink(filepath.Join(dir, collision), filepath.Join(dir, "b.test.ts")); err != nil {
		t.Fatal(err)
	}
	a := New()
	s := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, dir, s.Apply); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ selected, finished []string }{
		{nil, []string{fooID, barID}},
		{[]string{fooID}, []string{fooID}},
		{[]string{barFileID}, []string{barID}},
		{[]string{barID}, []string{barID}},
	} {
		finished := make(map[string]bool)
		if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: tc.selected}, func(e event.Event) {
			s.Apply(e)
			if e.Type == event.TypeNodeFinished {
				finished[e.NodeID] = true
			}
		}); err != nil {
			t.Fatal(err)
		}
		if len(finished) != len(tc.finished) {
			t.Fatalf("selection %v ran unexpected tests: %v", tc.selected, finished)
		}
		for _, id := range tc.finished {
			if !finished[id] {
				t.Fatalf("selection %v did not run %q: %v", tc.selected, id, finished)
			}
		}
		foo, bar := named(t, s, "foo"), named(t, s, "bar")
		if foo.Kind != event.KindTest || bar.Kind != event.KindTest || foo.Status != event.StatusPass || bar.Status != event.StatusPass {
			t.Fatalf("file collision lost test outcomes: foo=%+v bar=%+v", foo, bar)
		}
		for _, tc := range []struct{ id, file string }{
			{foo.ID, "a.test.ts"},
			{bar.ID, collision},
		} {
			if loc, ok := a.Locate(tc.id); !ok || filepath.Base(loc.File) != tc.file || loc.Line != 2 {
				t.Fatalf("collision changed editor target %q: %+v, %v", tc.id, loc, ok)
			}
		}
		if summary := s.Summary(); summary.Total != 2 || summary.Passed != 2 {
			t.Fatalf("file collision changed summary: %+v", summary)
		}
	}
}

func TestRealBunCaseAliasedProject(t *testing.T) {
	requireBun(t)
	base := t.TempDir()
	root := filepath.Join(base, "case-project")
	writeBunFiles(t, root, map[string]string{
		"case.test.ts": "import {test} from 'bun:test';\ntest('case alias',()=>{});\n",
	})
	alias := filepath.Join(base, "CASE-PROJECT")
	if _, err := os.Stat(alias); errors.Is(err, os.ErrNotExist) {
		t.Skip("case-sensitive filesystem")
	} else if err != nil {
		t.Fatal(err)
	}
	a := New()
	s := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, alias, s.Apply); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := a.Run(ctx, alias, adapter.Selection{NodeIDs: []string{"bun:case.test.ts"}}, s.Apply); err != nil {
			t.Fatal(err)
		}
		if summary := s.Summary(); summary.Total != 1 || summary.Passed != 1 {
			t.Fatalf("case alias produced duplicate roots or unresolved outcomes: %+v", summary)
		}
		node := s.Get("bun:case.test.ts::test:case+alias@2#1")
		if node == nil || node.ParentID != "bun:case.test.ts" || node.Location == nil || filepath.Base(node.Location.File) != "case.test.ts" || s.Get(runtimeID) != nil {
			t.Fatalf("case alias changed native identity: %+v", node)
		}
	}
}

func TestRealBunRuntimeDiagnosticSource(t *testing.T) {
	requireBun(t)
	dir := t.TempDir()
	writeBunFiles(t, dir, map[string]string{
		"setup.test.ts": "import 'bun:test';\nthrow new Error('setup failure');\n",
	})
	a := New()
	s := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, dir, s.Apply); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(ctx, dir, adapter.Selection{}, s.Apply); err == nil {
		t.Fatal("module error was not reported")
	}
	path, err := canonicalPath(filepath.Join(dir, "setup.test.ts"))
	if err != nil {
		t.Fatal(err)
	}
	node := s.Get(runtimeID)
	if node == nil || node.Status != event.StatusError || node.Failure == nil || len(node.Failure.Frames) == 0 {
		t.Fatalf("runtime error lost its failure context: %+v", node)
	}
	frame := node.Failure.Frames[0]
	loc, ok := a.Locate(runtimeID)
	if frame.File != path || frame.Line != 2 || frame.Col <= 0 || !ok || loc.File != frame.File || loc.Line != frame.Line || loc.Col != frame.Col {
		t.Fatalf("runtime error lost source navigation: frame=%+v location=%+v found=%v", frame, loc, ok)
	}
}

func TestRealBunEmptyDescribesDoNotBecomeRunnableLeaves(t *testing.T) {
	requireBun(t)
	dir := t.TempDir()
	writeBunFiles(t, dir, map[string]string{
		"empty.test.ts": "import {describe,test} from 'bun:test';\ndescribe('empty',()=>{});\ndescribe('outer',()=>{describe('also empty',()=>{});test('ok',()=>{});});\n",
	})
	a := New()
	s := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, dir, s.Apply); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := a.Run(ctx, dir, adapter.Selection{}, s.Apply); err != nil {
			t.Fatal(err)
		}
		if summary := s.Summary(); summary.Total != 1 || summary.Passed != 1 {
			t.Fatalf("empty describes polluted runnable results: %+v", summary)
		}
		outer, child := named(t, s, "outer"), named(t, s, "ok")
		if child.ParentID != outer.ID || outer.Kind != event.KindSuite {
			t.Fatalf("nonempty describe hierarchy lost: outer=%+v child=%+v", outer, child)
		}
		for _, node := range collectNodes(s) {
			if node.Kind == event.KindSuite && len(node.Children) == 0 {
				t.Fatalf("empty describe published as a runnable leaf: %+v", node)
			}
		}
	}
}

func TestRealBunLinkedDirectoryImportDetection(t *testing.T) {
	requireBun(t)
	base := t.TempDir()
	root, external := filepath.Join(base, "project"), filepath.Join(base, "external")
	writeBunFiles(t, root, map[string]string{"package.json": "{}"})
	writeBunFiles(t, external, map[string]string{
		"native.test.ts": "import {test} from 'bun:test';test('directory link',()=>{});",
	})
	if err := os.Symlink(external, filepath.Join(root, "tests")); err != nil {
		t.Fatal(err)
	}
	a := New()
	detected, ok := a.Detect(root)
	if !ok || detected.RootDir != root {
		t.Fatalf("linked native project was not registered: %+v, %v", detected, ok)
	}
	s := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, root, s.Apply); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := a.Run(ctx, root, adapter.Selection{}, s.Apply); err != nil {
			t.Fatal(err)
		}
		if sum := s.Summary(); sum.Total != 1 || sum.Passed != 1 {
			t.Fatalf("linked directory runtime identities diverged from discovery: %+v", sum)
		}
		n := named(t, s, "directory link")
		if n.ParentID != "bun:../external/native.test.ts" || s.Get(runtimeID) != nil {
			t.Fatalf("linked file lost its identity: %+v", n)
		}
	}
}

func TestRealBunRuntimeOnlyAliasSelections(t *testing.T) {
	requireBun(t)
	base := t.TempDir()
	root := filepath.Join(base, "project")
	writeBunFiles(t, root, map[string]string{"package.json": bunScriptPackage(t, "bun test")})
	titles := []string{"dist", "vendor", "testdata", "build", "coverage", "outside", "directory", "uppercase", "uppercase-extension"}
	sources := make(map[string]string)
	for _, title := range titles {
		source := filepath.Join(root, title, "source")
		alias := filepath.Join(root, title, "entry.test.ts")
		if title == "outside" {
			source = filepath.Join(base, "external", "source")
			alias = filepath.Join(root, "dist", "outside.test.ts")
		}
		if title == "directory" {
			source = filepath.Join(base, "shared", "source")
			alias = filepath.Join(base, "shared", "dist", "entry.test.ts")
			if err := os.Symlink(filepath.Join(base, "shared"), filepath.Join(root, "tests")); err != nil {
				t.Fatal(err)
			}
		}
		if title == "uppercase" {
			source = filepath.Join(root, "dist", "uppercase-source")
			alias = filepath.Join(root, "dist", "uppercase.TEST.ts")
		}
		if title == "uppercase-extension" {
			source = filepath.Join(root, "dist", "case-source")
			alias = filepath.Join(root, "dist", "z.test.ts")
		}
		writeBunFiles(t, filepath.Dir(source), map[string]string{
			filepath.Base(source): "import {test} from 'bun:test';test('" + title + "',()=>{});",
		})
		physical, err := filepath.EvalSymlinks(source)
		if err != nil {
			t.Fatal(err)
		}
		sources[title] = physical
		if err := os.MkdirAll(filepath.Dir(alias), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(source, alias); err != nil {
			t.Fatal(err)
		}
		if title == "uppercase-extension" {
			// Bun discovers this spelling during a full run but rejects its
			// uppercase extension when passed as an exact positional argument.
			if err := os.Symlink(source, filepath.Join(root, "dist", "A.TEST.TS")); err != nil {
				t.Fatal(err)
			}
		}
	}
	a := New()
	s := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, root, s.Apply); err != nil {
		t.Fatal(err)
	}
	if roots := s.Snapshot(); len(roots) != 0 {
		t.Fatalf("fixture is not runtime-only: %+v", roots)
	}
	if err := a.Run(ctx, root, adapter.Selection{}, s.Apply); err != nil {
		t.Fatal(err)
	}
	for _, title := range titles {
		n := named(t, s, title)
		if n.Location == nil || n.Location.File != sources[title] || n.Location.Line != 1 {
			t.Fatalf("runtime alias lost its physical source: %+v", n)
		}
		id, fileID := n.ID, n.ParentID
		source := *n.Location
		for _, selection := range []string{fileID, id} {
			finished := make(map[string]bool)
			if err := a.Run(ctx, root, adapter.Selection{NodeIDs: []string{selection}}, func(e event.Event) {
				s.Apply(e)
				if e.Type == event.TypeNodeFinished {
					finished[e.NodeID] = true
				}
			}); err != nil {
				t.Fatal(err)
			}
			if len(finished) != 1 || !finished[id] {
				t.Fatalf("runtime selection %q ran the wrong tests: %v", selection, finished)
			}
			if loc, ok := a.Locate(id); !ok || loc != source || named(t, s, title).ID != id {
				t.Fatalf("runnable alias changed source or identity for %q: %+v, %v", id, loc, ok)
			}
			if sum := s.Summary(); sum.Total != len(titles) || sum.Passed != len(titles) || s.Get(runtimeID) != nil {
				t.Fatalf("runtime alias selection corrupted outcomes: %+v", sum)
			}
		}
	}
}

func TestRealBunUppercaseSourceSelections(t *testing.T) {
	requireBun(t)
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{
		"package.json":  bunScriptPackage(t, "bun test"),
		"helper.ts":     "export {test,expect} from 'bun:test';export const value=42;",
		"A.TEST.TS":     "import {test,expect,value} from './helper';\ntest('uppercase first',()=>expect(value).toBe(42));\ntest('uppercase second',()=>expect(value+1).toBe(43));\n",
		"other.test.ts": "import {test} from 'bun:test';test('unrelated sibling',()=>{});",
	})
	a := New()
	ctx := runContext(t)
	full := engine.New()
	if err := a.Discover(ctx, root, full.Apply); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(ctx, root, adapter.Selection{}, full.Apply); err != nil {
		t.Fatal(err)
	}
	first, second := named(t, full, "uppercase first"), named(t, full, "uppercase second")
	source, err := canonicalPath(filepath.Join(root, "A.TEST.TS"))
	if err != nil {
		t.Fatal(err)
	}
	if summary := full.Summary(); summary.Total != 3 || summary.Passed != 3 {
		t.Fatalf("full native uppercase run: %+v", summary)
	}
	for _, selection := range []string{first.ID, first.ParentID, first.ID} {
		selected := engine.New()
		if err := a.Run(ctx, root, adapter.Selection{NodeIDs: []string{selection}}, selected.Apply); err != nil {
			t.Fatal(err)
		}
		if summary := selected.Summary(); summary.Total != 2 || summary.Passed != 2 || selected.Get(runtimeID) != nil {
			t.Fatalf("uppercase file selection %q ran unrelated tests: %+v", selection, summary)
		}
		for _, declaration := range []*engine.Node{first, second} {
			got := named(t, selected, declaration.Name)
			loc, ok := a.Locate(got.ID)
			if got.ID != declaration.ID || got.ParentID != declaration.ParentID ||
				got.Location == nil || declaration.Location == nil || *got.Location != *declaration.Location ||
				!ok || loc.File != source || loc != *declaration.Location {
				t.Fatalf("uppercase selection changed source identity: before=%+v after=%+v location=%+v", declaration, got, loc)
			}
		}
	}
}

func TestRealBunUppercaseExtensionlessAliasSelections(t *testing.T) {
	requireBun(t)
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{
		"package.json":     bunScriptPackage(t, "bun test"),
		"source/helper.ts": "export {test,expect} from 'bun:test';export const value=42;",
		"source/entry":     "import {test,expect,value} from './helper';\ntest('uppercase alias first',()=>expect(value).toBe(42));\ntest('uppercase alias second',()=>expect(value+1).toBe(43));\n",
		"other.test.ts":    "import {test} from 'bun:test';test('unrelated sibling',()=>{});",
	})
	if err := os.Symlink(filepath.Join(root, "source", "entry"), filepath.Join(root, "A.TEST.TS")); err != nil {
		t.Fatal(err)
	}
	a := New()
	ctx := runContext(t)
	full := engine.New()
	if err := a.Discover(ctx, root, full.Apply); err != nil {
		t.Fatal(err)
	}
	if roots := full.Snapshot(); len(roots) != 1 || roots[0].Name != "other.test.ts" {
		t.Fatalf("uppercase alias must remain runtime-only: %+v", roots)
	}
	if err := a.Run(ctx, root, adapter.Selection{}, full.Apply); err != nil {
		t.Fatal(err)
	}
	first, second := named(t, full, "uppercase alias first"), named(t, full, "uppercase alias second")
	source, err := canonicalPath(filepath.Join(root, "source", "entry"))
	if err != nil {
		t.Fatal(err)
	}
	if summary := full.Summary(); summary.Total != 3 || summary.Passed != 3 {
		t.Fatalf("full native uppercase alias run: %+v", summary)
	}
	for _, selection := range []string{first.ID, first.ParentID, first.ID} {
		selected := engine.New()
		if err := a.Run(ctx, root, adapter.Selection{NodeIDs: []string{selection}}, selected.Apply); err != nil {
			t.Fatal(err)
		}
		if summary := selected.Summary(); summary.Total != 2 || summary.Passed != 2 || selected.Get(runtimeID) != nil {
			t.Fatalf("uppercase alias selection %q ran unrelated tests: %+v", selection, summary)
		}
		for _, declaration := range []*engine.Node{first, second} {
			got := named(t, selected, declaration.Name)
			loc, ok := a.Locate(got.ID)
			if got.ID != declaration.ID || got.ParentID != declaration.ParentID ||
				got.Location == nil || declaration.Location == nil || *got.Location != *declaration.Location ||
				!ok || loc.File != source || loc != *declaration.Location {
				t.Fatalf("uppercase alias changed source identity: before=%+v after=%+v location=%+v", declaration, got, loc)
			}
		}
	}
}

func TestRealBunUppercaseSourceSelectionIgnoresUnrelatedLoop(t *testing.T) {
	requireBun(t)
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{
		"package.json": "{}",
		"A.test.TS":    "import {test,expect} from 'bun:test';test('uppercase source',()=>expect(42).toBe(42));",
	})
	a := New()
	ctx := runContext(t)
	full := engine.New()
	if err := a.Run(ctx, root, adapter.Selection{}, full.Apply); err != nil {
		t.Fatal(err)
	}
	declaration := named(t, full, "uppercase source")
	if summary := full.Summary(); summary.Total != 1 || summary.Passed != 1 || full.Get(runtimeID) != nil {
		t.Fatalf("uppercase full run: %+v", summary)
	}
	if err := os.Symlink("loop.test.ts", filepath.Join(root, "loop.test.ts")); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{declaration.ID, declaration.ParentID} {
		selected := engine.New()
		if err := a.Run(ctx, root, adapter.Selection{NodeIDs: []string{id}}, selected.Apply); err != nil {
			t.Fatal(err)
		}
		if summary := selected.Summary(); summary.Total != 1 || summary.Passed != 1 || selected.Get(runtimeID) != nil {
			t.Fatalf("uppercase source selection %q: %+v", id, summary)
		}
		n := named(t, selected, declaration.Name)
		if n.ID != declaration.ID || n.ParentID != declaration.ParentID || n.Location == nil || declaration.Location == nil || *n.Location != *declaration.Location {
			t.Fatalf("uppercase selection changed source identity: before=%+v after=%+v", declaration, n)
		}
	}
}

func TestRealBunRuntimeAliasSelectionsIgnoreUnrelatedLoop(t *testing.T) {
	requireBun(t)
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{
		"package.json": "{}",
		"dist/source":  "import {test,expect} from 'bun:test';test('runtime alias',()=>expect(42).toBe(42));",
	})
	alias := filepath.Join(root, "dist", "entry.test.ts")
	if err := os.Symlink("source", alias); err != nil {
		t.Fatal(err)
	}
	a := New()
	ctx := runContext(t)
	full := engine.New()
	if err := a.Discover(ctx, root, full.Apply); err != nil {
		t.Fatal(err)
	}
	if roots := full.Snapshot(); len(roots) != 0 {
		t.Fatalf("generated alias must remain runtime-only: %+v", roots)
	}
	if err := a.Run(ctx, root, adapter.Selection{}, full.Apply); err != nil {
		t.Fatal(err)
	}
	declaration := named(t, full, "runtime alias")
	if summary := full.Summary(); summary.Total != 1 || summary.Passed != 1 || full.Get(runtimeID) != nil {
		t.Fatalf("initial alias run: %+v", summary)
	}
	// The walker encounters this unrelated failure before recovering the alias.
	if err := os.Symlink("a-loop.test.ts", filepath.Join(root, "a-loop.test.ts")); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{declaration.ID, declaration.ParentID} {
		selected := engine.New()
		if err := a.Run(ctx, root, adapter.Selection{NodeIDs: []string{id}}, selected.Apply); err != nil {
			t.Fatal(err)
		}
		if summary := selected.Summary(); summary.Total != 1 || summary.Passed != 1 || selected.Get(runtimeID) != nil {
			t.Fatalf("alias selection %q: %+v", id, summary)
		}
		n := named(t, selected, declaration.Name)
		if n.ID != declaration.ID || n.ParentID != declaration.ParentID ||
			n.Location == nil || declaration.Location == nil || *n.Location != *declaration.Location {
			t.Fatalf("alias selection changed source identity: before=%+v after=%+v", declaration, n)
		}
		// Invalidate the cached spelling so the next selection also has to
		// recover its alias rather than bypassing the unrelated walk error.
		next := filepath.Join(root, "dist", "next-"+filepath.Base(alias))
		if err := os.Rename(alias, next); err != nil {
			t.Fatal(err)
		}
		alias = next
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	for _, id := range []string{declaration.ID, declaration.ParentID} {
		selected := engine.New()
		if err := a.Run(cancelled, root, adapter.Selection{NodeIDs: []string{id}}, selected.Apply); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled alias selection returned %v", err)
		}
		if nodes := selected.Snapshot(); len(nodes) != 0 {
			t.Fatalf("cancelled selection manufactured results: %+v", nodes)
		}
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	selected := engine.New()
	if err := a.Run(ctx, root, adapter.Selection{NodeIDs: []string{declaration.ID}}, selected.Apply); !errors.Is(err, syscall.ELOOP) {
		t.Fatalf("unresolved alias lost the retained walk error: %v", err)
	}
	if diagnostic := selected.Get(runtimeID); diagnostic == nil || diagnostic.Status != event.StatusError {
		t.Fatalf("unresolved selection did not report its error: %+v", diagnostic)
	}
}

func TestRealBunNativeConfigurationForms(t *testing.T) {
	requireBun(t)
	for _, tc := range []struct{ name, config, directory string }{
		{"legacy integer", "[test]\nroot='tests'\ntimeout=010\n", "tests"},
		{"uppercase integer", "[test]\nroot='tests'\ntimeout=0X10\n", "tests"},
		{"wide ignored integer", "unused=9223372036854775808\n[test]\nroot='tests'\n", "tests"},
		{"native define key", "[define]\n$DEBUG=\"true\"\n[test]\nroot='tests'\n", "tests"},
		{"native dotted keys", "$meta.@entry:flag='native'\n[test]\nroot='tests'\n", "tests"},
		{"native table keys", "[$meta.@entry:flag]\n$DEBUG=true\n[test]\nroot='tests'\n", "tests"},
		{"native inline keys", "metadata={$DEBUG=true,@entry:flag='native'}\n[test]\nroot='tests'\n", "tests"},
		{"native numeric keys", "metadata . 1.2='native'\n[test]\nroot='tests'\n", "tests"},
		{"multiline basic CR", "[test]\nunused=\"\"\"a\rb\"\"\"\nroot='tests'\n", "tests"},
		{"multiline literal CR", "[test]\nunused='''a\rb'''\nroot='tests'\n", "tests"},
		{"multiline basic CRLF", "[test]\nunused=\"\"\"a\r\nb\"\"\"\nroot='tests'\n", "tests"},
		{"multiline literal CRLF", "[test]\nunused='''a\r\nb'''\nroot='tests'\n", "tests"},
		{"multiline escaped CR", "[test]\nunused=\"\"\"a\rb\\n\"\"\"\nroot='tests'\n", "tests"},
		{"overflow root falls back", "[test]\nroot=1e309\n", "."},
		{"negative overflow root falls back", "[test]\nroot=-1.e309\n", "."},
		{"fractional overflow root falls back", "[test]\nroot=.5e310\n", "."},
		{"spaced negative test value is ignored", "test = - 1\n", "."},
		{"spaced positive metadata", "unused = + 1\n[test]\nroot='tests'\n", "tests"},
		{"semicolon comment", "; project config\n[test]\nroot='tests'\n", "tests"},
		{"padded Unicode", "[test]\nroot=\"tests\\u{0000020}cases\"\n", "tests cases"},
		{"numeric root falls back", "[test]\nroot=42\n", "."},
		{"boolean root falls back", "[test]\nroot=true\n", "."},
		{"array root falls back", "[test]\nroot=['missing']\n", "."},
		{"table root falls back", "[test]\nroot={directory='missing'}\n", "."},
		{"string test entry is ignored", "test='not a table'\n", "."},
		{"boolean test entry is ignored", "test=false\n", "."},
		{"array test table is ignored", "[[test]]\nroot='missing'\n", "."},
		{"same-line assignments", "[test]\nroot='tests' coverage=false\n", "tests"},
		{"adjacent assignments", "[test]\nroot='tests'coverage=false\n", "tests"},
		{"adjacent quoted colon assignments", "[test]\n\"root\":\"tests\"\"coverage\":false\n", "tests"},
		{"at-sign root", "[test]\nroot=@tests\n", "@tests"},
		{"quoted colon assignment", "[test]\n\"root\": \"tests\"\n", "tests"},
		{"dotted quoted colon assignment", "test.\"root\": tests\n", "tests"},
		{"inline quoted colon assignment", "\"test\": {\"root\": tests}\n", "tests"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			helper := "../helper"
			if tc.directory == "." {
				helper = "./helper"
			}
			files := map[string]string{
				"package.json":                   bunScriptPackage(t, "bun test"),
				"bunfig.toml":                    tc.config,
				"helper.ts":                      "export {test} from 'bun:test';",
				tc.directory + "/native.test.ts": "import {test} from '" + helper + "';test('native configuration',()=>{});",
			}
			if tc.directory != "tests" && tc.directory != "." {
				files["tests/unrelated.test.ts"] = "import {test} from '../helper';test('wrong root',()=>{});"
			}
			writeBunFiles(t, root, files)
			a := New()
			if detection, ok := a.Detect(root); !ok || detection.RootDir != root {
				t.Fatalf("native config detection: %+v, %v", detection, ok)
			}
			s := engine.New()
			ctx := runContext(t)
			if err := a.Discover(ctx, root, s.Apply); err != nil {
				t.Fatal(err)
			}
			file, err := canonicalPath(filepath.Join(root, tc.directory, "native.test.ts"))
			if err != nil {
				t.Fatal(err)
			}
			if nodes := s.Snapshot(); len(nodes) != 1 || nodes[0].Location == nil || nodes[0].Location.File != file {
				t.Fatalf("native config discovered the wrong root: %+v", nodes)
			}
			if err := a.Run(ctx, root, adapter.Selection{}, s.Apply); err != nil {
				t.Fatal(err)
			}
			n := named(t, s, "native configuration")
			if n.Status != event.StatusPass || n.Location == nil || n.Location.File != file {
				t.Fatalf("native config runtime source mismatch: %+v", n)
			}
			if summary := s.Summary(); summary.Total != 1 || summary.Passed != 1 || s.Get(runtimeID) != nil {
				t.Fatalf("native config runtime root mismatch: %+v", summary)
			}
		})
	}
}

func TestRealBunManifestNumericLookahead(t *testing.T) {
	requireBun(t)
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{
		"package.json":   `{"scripts":{"test":"bun test"}} 1+`,
		"helper.js":      `export {test} from "bun:test";`,
		"native.test.js": `import {test} from "./helper.js";test("numeric lookahead",()=>{});`,
	})
	a := New()
	if detection, ok := a.Detect(root); !ok || detection.RootDir != root {
		t.Fatalf("manifest numeric lookahead prevented detection: %+v, %v", detection, ok)
	}
	s := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, root, s.Apply); err != nil {
		t.Fatal(err)
	}
	file, err := canonicalPath(filepath.Join(root, "native.test.js"))
	if err != nil {
		t.Fatal(err)
	}
	if nodes := s.Snapshot(); len(nodes) != 1 || nodes[0].Location == nil || nodes[0].Location.File != file {
		t.Fatalf("manifest numeric lookahead changed discovery: %+v", nodes)
	}
	if err := a.Run(ctx, root, adapter.Selection{}, s.Apply); err != nil {
		t.Fatal(err)
	}
	n := named(t, s, "numeric lookahead")
	if n.Status != event.StatusPass || n.Location == nil || n.Location.File != file {
		t.Fatalf("manifest numeric lookahead lost native test: %+v", n)
	}
	if summary := s.Summary(); summary.Total != 1 || summary.Passed != 1 || s.Get(runtimeID) != nil {
		t.Fatalf("manifest numeric lookahead failed: %+v", summary)
	}
}

func TestRealBunConfiguredExtensionlessAliasSelections(t *testing.T) {
	requireBun(t)
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{
		"package.json": bunScriptPackage(t, "bun test"),
		"bunfig.toml":  "[test]\nroot='entry.ts'\n",
		"source":       "import {test} from 'bun:test';test('configured entry',()=>{});",
	})
	if err := os.Symlink("source", filepath.Join(root, "entry.ts")); err != nil {
		t.Fatal(err)
	}
	a := New()
	s := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, root, s.Apply); err != nil {
		t.Fatal(err)
	}
	if roots := s.Snapshot(); len(roots) != 0 {
		t.Fatalf("configured alias broadened static filename discovery: %+v", roots)
	}
	if err := a.Run(ctx, root, adapter.Selection{}, s.Apply); err != nil {
		t.Fatal(err)
	}
	n := named(t, s, "configured entry")
	source, err := canonicalPath(filepath.Join(root, "source"))
	if err != nil {
		t.Fatal(err)
	}
	if n.Location == nil || n.Location.File != source || n.ParentID != "bun:source" {
		t.Fatalf("configured alias lost its canonical source: %+v", n)
	}
	for _, selection := range []string{n.ID, n.ParentID} {
		finished := make(map[string]event.Status)
		if err := a.Run(ctx, root, adapter.Selection{NodeIDs: []string{selection}}, func(e event.Event) {
			s.Apply(e)
			if e.Type == event.TypeNodeFinished {
				finished[e.NodeID] = e.Status
			}
		}); err != nil {
			t.Fatal(err)
		}
		if len(finished) != 1 || finished[n.ID] != event.StatusPass {
			t.Fatalf("configured alias selection %q did not rerun its test: %v", selection, finished)
		}
		if summary := s.Summary(); summary.Total != 1 || summary.Passed != 1 || s.Get(runtimeID) != nil {
			t.Fatalf("configured alias selection changed outcomes: %+v", summary)
		}
	}
}

func TestRealBunReopenedConfiguration(t *testing.T) {
	requireBun(t)
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{
		"bunfig.toml":    "[test]\nroot='.'\n[test]\ncoverage=false\n",
		"helper.ts":      `export {test} from "bun:test";`,
		"native.test.ts": `import {test} from "./helper";test("reopened config",()=>{});`,
	})
	a := New()
	if detection, ok := a.Detect(root); !ok || detection.RootDir != root {
		t.Fatalf("native reopened config was not detected: %+v, %v", detection, ok)
	}
	s := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, root, s.Apply); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(ctx, root, adapter.Selection{}, s.Apply); err != nil {
		t.Fatal(err)
	}
	if n := named(t, s, "reopened config"); n.Status != event.StatusPass || n.ParentID != "bun:native.test.ts" {
		t.Fatalf("reopened native config changed the runtime test: %+v", n)
	}
	if summary := s.Summary(); summary.Total != 1 || summary.Passed != 1 || s.Get(runtimeID) != nil {
		t.Fatalf("reopened native config did not pass: %+v", summary)
	}
}

func TestRealBunChangedEntrypointAliases(t *testing.T) {
	requireBun(t)
	cases := []struct {
		name        string
		source      string
		retarget    bool
		replacement bool
		rediscover  bool
	}{
		{name: "removed after rediscovery", source: "actual.test.ts", rediscover: true},
		{name: "retargeted without rediscovery", source: "actual.test.ts", retarget: true},
		{name: "replacement for extensionless target", source: "source", retarget: true, replacement: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json": "{}",
				tc.source:      "import {test} from 'bun:test';test('actual',()=>{});",
			})
			alias := filepath.Join(root, "z.test.ts")
			if err := os.Symlink(tc.source, alias); err != nil {
				t.Fatal(err)
			}
			a := New()
			ctx := runContext(t)
			if err := a.Discover(ctx, root, func(event.Event) {}); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(alias); err != nil {
				t.Fatal(err)
			}
			if tc.retarget {
				writeBunFiles(t, root, map[string]string{
					"other.ts": "import {test} from 'bun:test';test('other',()=>{});",
				})
				if err := os.Symlink("other.ts", alias); err != nil {
					t.Fatal(err)
				}
			}
			if tc.replacement {
				if err := os.Symlink(tc.source, filepath.Join(root, "replacement.test.ts")); err != nil {
					t.Fatal(err)
				}
			}
			if tc.rediscover {
				if err := a.Discover(ctx, root, func(event.Event) {}); err != nil {
					t.Fatal(err)
				}
			}
			full := engine.New()
			if err := a.Run(ctx, root, adapter.Selection{}, full.Apply); err != nil {
				t.Fatal(err)
			}
			count := 1
			if tc.retarget {
				count++
			}
			if sum := full.Summary(); sum.Total != count || sum.Passed != count {
				t.Fatalf("full run after alias change: %+v", sum)
			}
			declaration := named(t, full, "actual")
			physical, err := filepath.EvalSymlinks(filepath.Join(root, tc.source))
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{declaration.ParentID, declaration.ID} {
				selected := engine.New()
				if err := a.Run(ctx, root, adapter.Selection{NodeIDs: []string{id}}, selected.Apply); err != nil {
					t.Fatal(err)
				}
				if sum := selected.Summary(); sum.Total != 1 || sum.Passed != 1 {
					t.Fatalf("selection %q after alias change: %+v", id, sum)
				}
				n := named(t, selected, "actual")
				if n.ID != declaration.ID || n.ParentID != declaration.ParentID || n.Location == nil || n.Location.File != physical {
					t.Fatalf("alias change altered selected source or identity: %+v", n)
				}
			}
		})
	}
}

func TestRealBunConfiguredRootAliasSelection(t *testing.T) {
	requireBun(t)
	base := t.TempDir()
	root, external := filepath.Join(base, "project"), filepath.Join(base, "external")
	writeBunFiles(t, root, map[string]string{
		"package.json": "{}",
		"bunfig.toml":  "[test]\nroot = '../external'\n",
	})
	writeBunFiles(t, external, map[string]string{
		"dist/source": "import {test} from 'bun:test';test('selected external',()=>{});",
	})
	if err := os.Symlink("source", filepath.Join(external, "dist", "entry.test.ts")); err != nil {
		t.Fatal(err)
	}
	// Native discovery ignores this link outside test.root. Recovering a
	// runtime-only alias must not visit it before the configured test tree.
	if err := os.Symlink("unrelated.test.ts", filepath.Join(root, "unrelated.test.ts")); err != nil {
		t.Fatal(err)
	}
	for _, selectionKind := range []string{"test", "file"} {
		t.Run(selectionKind, func(t *testing.T) {
			a := New()
			ctx := runContext(t)
			discovery := engine.New()
			if err := a.Discover(ctx, root, discovery.Apply); err != nil {
				t.Fatal(err)
			}
			if roots := discovery.Snapshot(); len(roots) != 0 {
				t.Fatalf("generated alias unexpectedly discovered: %+v", roots)
			}
			full := engine.New()
			if err := a.Run(ctx, root, adapter.Selection{}, full.Apply); err != nil {
				t.Fatal(err)
			}
			declaration := named(t, full, "selected external")
			id := declaration.ID
			if selectionKind == "file" {
				id = declaration.ParentID
			}
			selected := engine.New()
			if err := a.Run(ctx, root, adapter.Selection{NodeIDs: []string{id}}, selected.Apply); err != nil {
				t.Fatal(err)
			}
			if summary := selected.Summary(); summary.Total != 1 || summary.Passed != 1 || summary.Errored != 0 {
				t.Fatalf("configured-root selection: %+v", summary)
			}
			got := named(t, selected, "selected external")
			if got.ID != declaration.ID || got.ParentID != declaration.ParentID || got.Location == nil || declaration.Location == nil || *got.Location != *declaration.Location {
				t.Fatalf("selected alias changed identity/source: before=%+v after=%+v", declaration, got)
			}
		})
	}
}

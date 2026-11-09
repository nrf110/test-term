package bun

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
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
		name     string
		messages []string
		readErr  error
		waitErr  error
		waiting  bool
		want     bool
	}{
		{name: "no declarations", readErr: os.ErrNotExist, want: true},
		{name: "describe only", messages: []string{suite}, readErr: os.ErrNotExist, want: true},
		{name: "declared test", messages: []string{test}, readErr: os.ErrNotExist},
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
			for _, message := range tc.messages {
				if err := p.handle([]byte(message), time.Now()); err != nil {
					t.Fatal(err)
				}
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

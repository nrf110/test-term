package bun

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
	"github.com/nrf110/test-term/internal/runner"
)

func ownershipProject(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func ownershipNodesOfKind(s *engine.Session, kind event.Kind) []*engine.Node {
	var nodes []*engine.Node
	for _, node := range collectNodes(s) {
		if node.Kind == kind {
			nodes = append(nodes, node)
		}
	}
	return nodes
}

func TestRealBunImportedFactoryOwnership(t *testing.T) {
	requireBun(t)
	for _, nested := range []bool{false, true} {
		t.Run(map[bool]string{false: "top-level", true: "inside-describe"}[nested], func(t *testing.T) {
			dir := ownershipProject(t)
			registration := "register();"
			if nested {
				registration = "describe('imported factory', () => { register(); });"
			}
			writeBunFiles(t, dir, map[string]string{
				"factory.ts": "import {test, expect} from 'bun:test';\n" +
					"export function register() {\n" +
					"  test('factory failure', () => expect('actual').toBe('expected'));\n" +
					"}\n",
				"main.test.ts": "import {test, describe, expect} from 'bun:test';\n" +
					"import {register} from './factory';\n" +
					"test('entry sibling', () => expect(1).toBe(1));\n" + registration + "\n",
				"other.test.ts": "import {test, expect} from 'bun:test';\n" +
					"test('unrelated entry', () => expect(2).toBe(2));\n",
			})
			ctx := runContext(t)
			a := New()
			s := engine.New()
			if err := a.Discover(ctx, dir, s.Apply); err != nil {
				t.Fatal(err)
			}
			if err := a.Run(ctx, dir, adapter.Selection{}, s.Apply); err != nil {
				t.Fatal(err)
			}
			if sum := s.Summary(); sum.Total != 3 || sum.Passed != 2 || sum.Failed != 1 || sum.Errored != 0 {
				t.Fatalf("imported factory results: %+v", sum)
			}
			if files := ownershipNodesOfKind(s, event.KindFile); len(files) != 2 {
				t.Fatalf("factory created a phantom file root: %+v", files)
			}
			for _, file := range ownershipNodesOfKind(s, event.KindFile) {
				if file.Location == nil || (file.Location.File != filepath.Join(dir, "main.test.ts") && file.Location.File != filepath.Join(dir, "other.test.ts")) {
					t.Fatalf("unexpected runnable file: %+v", file)
				}
			}
			failure := named(t, s, "factory failure")
			if failure.Status != event.StatusFail || len(ownershipNodesOfKind(s, event.KindTest)) != 3 {
				t.Fatalf("factory leaf duplicated or lost failure: %+v", collectNodes(s))
			}
			wantSource := filepath.Join(dir, "factory.ts")
			if failure.Location == nil || failure.Location.File != wantSource || failure.Location.Line != 3 {
				t.Fatalf("factory source metadata: %+v", failure.Location)
			}
			if loc, ok := a.Locate(failure.ID); !ok || loc.File != wantSource || loc.Line != 3 {
				t.Fatalf("factory source lookup: %+v, found=%v", loc, ok)
			}
			parent := s.Get(failure.ParentID)
			if parent == nil {
				t.Fatal("factory test has no parent")
			}
			if nested {
				if parent.Kind != event.KindSuite || parent.Name != "imported factory" {
					t.Fatalf("factory lost its importing describe: %+v", parent)
				}
				parent = s.Get(parent.ParentID)
			}
			if parent == nil || parent.Kind != event.KindFile || parent.Location == nil || parent.Location.File != filepath.Join(dir, "main.test.ts") {
				t.Fatalf("factory is not owned by its entrypoint: %+v", parent)
			}

			selected := engine.New()
			if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: []string{failure.ID}}, selected.Apply); err != nil {
				t.Fatalf("selected factory rerun: %v", err)
			}
			if sum := selected.Summary(); sum.Total != 2 || sum.Passed != 1 || sum.Failed != 1 || sum.Errored != 0 {
				t.Fatalf("selected factory did not execute only its containing entrypoint: %+v", sum)
			}
			if named(t, selected, "factory failure").Status != event.StatusFail || named(t, selected, "entry sibling").Status != event.StatusPass {
				t.Fatal("selected factory rerun omitted its entrypoint's tests")
			}
			for _, node := range ownershipNodesOfKind(selected, event.KindTest) {
				if node.Name == "unrelated entry" {
					t.Fatal("selected factory rerun executed an unrelated entrypoint")
				}
			}

			started := ownershipFailedRerun(t, ctx, a, s, dir)
			if !started[failure.ID] || !started[named(t, s, "entry sibling").ID] {
				t.Fatalf("runner failed selection omitted the factory's entrypoint: %v", started)
			}
			if started[named(t, s, "unrelated entry").ID] {
				t.Fatal("runner failed selection executed an unrelated entrypoint")
			}
			if sum := s.Summary(); sum.Total != 3 || sum.Passed != 2 || sum.Failed != 1 || sum.Errored != 0 {
				t.Fatalf("failed rerun changed factory identities or results: %+v", sum)
			}
		})
	}
}

func ownershipFailedRerun(t *testing.T, base context.Context, a adapter.Adapter, s *engine.Session, dir string) map[string]bool {
	t.Helper()
	ctx, cancel := context.WithCancel(base)
	defer cancel()
	r := runner.New(ctx, s, []adapter.Detected{{Adapter: a, Detection: adapter.Detection{RootDir: dir}}})
	sub := s.Subscribe(1024)
	defer sub.Close()
	finished := false
	defer func() {
		cancel()
		if finished {
			return
		}
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for {
			select {
			case e := <-sub.C:
				if e.Type == event.TypeRunFinished {
					return
				}
			case <-timer.C:
				t.Error("cancelled factory failed-selection run did not stop")
				return
			}
		}
	}()
	r.Run(engine.Selection{Failed: true})
	started := make(map[string]bool)
	for {
		select {
		case e := <-sub.C:
			if e.Type == event.TypeNodeStarted {
				started[e.NodeID] = true
			}
			if e.Type == event.TypeRunFinished {
				finished = true
				return started
			}
		case <-ctx.Done():
			t.Fatalf("waiting for factory failed-selection run: %v", ctx.Err())
		}
	}
}

func TestRealBunSameNameSiblingSuiteOwnership(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	writeBunFiles(t, dir, map[string]string{
		"siblings.test.ts": "import {describe, test, expect} from 'bun:test';\n" +
			"describe('same', () => {\n" +
			"  test('first child', () => expect(1).toBe(1));\n" +
			"});\n" +
			"describe('same', () => {\n" +
			"  test('second child', () => expect(2).toBe(2));\n" +
			"});\n",
	})
	a := New()
	s := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, dir, s.Apply); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(ctx, dir, adapter.Selection{}, s.Apply); err != nil {
		t.Fatal(err)
	}
	if sum := s.Summary(); sum.Total != 2 || sum.Passed != 2 || sum.Failed != 0 || sum.Errored != 0 {
		t.Fatalf("same-name sibling suites duplicated or lost a test: %+v", sum)
	}
	suites := ownershipNodesOfKind(s, event.KindSuite)
	if len(suites) != 2 {
		t.Fatalf("same-name sibling suites merged: %+v", suites)
	}
	parents := make(map[int]*engine.Node)
	for _, suite := range suites {
		if suite.Name != "same" || suite.Location == nil || suite.Location.File != filepath.Join(dir, "siblings.test.ts") {
			t.Fatalf("unexpected suite metadata: %+v", suite)
		}
		parents[suite.Location.Line] = suite
	}
	first, second := named(t, s, "first child"), named(t, s, "second child")
	if parents[2] == nil || parents[5] == nil || first.ParentID != parents[2].ID || second.ParentID != parents[5].ID || first.ParentID == second.ParentID {
		t.Fatalf("incorrect sibling ownership: first=%+v second=%+v suites=%+v", first, second, suites)
	}
	if first.Status != event.StatusPass || second.Status != event.StatusPass || len(ownershipNodesOfKind(s, event.KindTest)) != 2 {
		t.Fatalf("unexpected sibling results: %+v", collectNodes(s))
	}
	file := s.Get(parents[2].ParentID)
	if parents[2].ParentID != parents[5].ParentID || file == nil || file.Kind != event.KindFile {
		t.Fatal("same-name describes are not siblings under their test file")
	}
}

func TestRealBunConcurrentDuplicateCompletionOwnership(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	release := filepath.Join(dir, "release")
	writeBunFiles(t, dir, map[string]string{
		"concurrent.test.ts": "import {test, expect, afterAll} from 'bun:test';\n" +
			"import {watch, existsSync} from 'node:fs';\n" +
			fmt.Sprintf("const release = %q;\n", release) +
			"const gate = Promise.withResolvers<void>();\n" +
			"const watcher = watch(import.meta.dir, () => { if (existsSync(release)) { watcher.close(); gate.resolve(); } });\n" +
			"afterAll(() => watcher.close());\n" +
			"for (const index of [0, 1]) {\n" +
			"  test.concurrent('same concurrent', async () => {\n" +
			"    if (index === 0) await gate.promise;\n" +
			"    expect(index).toBe(0);\n" +
			"  });\n" +
			"}\n",
	})
	a := New()
	s := engine.New()
	ctx, cancel := context.WithCancel(runContext(t))
	defer cancel()
	if err := a.Discover(ctx, dir, s.Apply); err != nil {
		t.Fatal(err)
	}
	var live []event.Event
	firstFinished := make(map[string]bool)
	declarations := make(map[string]event.Location)
	var releaseErr error
	emit := func(e event.Event) {
		s.Apply(e)
		if e.Type == event.TypeNodeDiscovered && e.NodeKind == event.KindTest && e.Name == "same concurrent" && e.Location != nil {
			declarations[e.NodeID] = *e.Location
		}
		if e.Type != event.TypeNodeFinished || firstFinished[e.NodeID] {
			return
		}
		node := s.Get(e.NodeID)
		if node == nil || node.Kind != event.KindTest || node.Name != "same concurrent" {
			return
		}
		firstFinished[e.NodeID] = true
		live = append(live, e)
		// Only a delivered live failure can release the earlier declaration.
		// This forces completion order without scheduling delays or sleeps.
		if e.Status == event.StatusFail {
			releaseErr = os.WriteFile(release, nil, 0600)
			if releaseErr != nil {
				cancel()
			}
		}
	}
	if err := a.Run(ctx, dir, adapter.Selection{}, emit); err != nil {
		t.Fatalf("concurrent run: %v (release error: %v)", err, releaseErr)
	}
	if releaseErr != nil {
		t.Fatal(releaseErr)
	}
	if len(live) != 2 || live[0].Status != event.StatusFail || live[1].Status != event.StatusPass || live[0].NodeID == live[1].NodeID {
		t.Fatalf("expected the second declaration to fail before the first passed: %+v", live)
	}
	if len(declarations) != 2 {
		t.Fatalf("same-line concurrent declarations were merged: %+v", declarations)
	}
	for _, loc := range declarations {
		if loc.File != filepath.Join(dir, "concurrent.test.ts") || loc.Line != 8 {
			t.Fatalf("expected identical declaration source locations: %+v", declarations)
		}
	}
	for _, terminal := range live {
		node := s.Get(terminal.NodeID)
		if node == nil || node.Status != terminal.Status {
			t.Fatalf("final reconciliation reassigned live outcome: live=%+v final=%+v", terminal, node)
		}
	}
	if sum := s.Summary(); sum.Total != 2 || sum.Passed != 1 || sum.Failed != 1 || sum.Errored != 0 {
		t.Fatalf("unexpected concurrent duplicate results: %+v", sum)
	}
	if len(ownershipNodesOfKind(s, event.KindTest)) != 2 {
		t.Fatalf("concurrent reconciliation created duplicate leaves: %+v", collectNodes(s))
	}
}

func TestRealBunCrossFileCollapsedFactoryOwnership(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	writeBunFiles(t, dir, map[string]string{
		"helper.ts": "import {describe, test, expect} from 'bun:test';\n" +
			"export function register(value: boolean) { describe('shared', () => { test('case', () => expect(value).toBe(true)); }); }\n",
		"a.test.ts": "import {register} from './helper';\nregister(true);\nregister(false);\n",
		"b.test.ts": "import {register} from './helper';\nregister(true);\n",
	})
	a := New()
	s := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, dir, s.Apply); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(ctx, dir, adapter.Selection{}, s.Apply); err != nil {
		t.Fatal(err)
	}
	if sum := s.Summary(); sum.Total != 3 || sum.Passed != 2 || sum.Failed != 1 || sum.Errored != 0 {
		t.Fatalf("cross-file factory reassigned outcomes: %+v", sum)
	}
	if files := ownershipNodesOfKind(s, event.KindFile); len(files) != 2 {
		t.Fatalf("factory created a phantom root: %+v", files)
	}
	if suites := ownershipNodesOfKind(s, event.KindSuite); len(suites) != 3 {
		t.Fatalf("identically declared factory suites merged: %+v", suites)
	}
	tests := ownershipNodesOfKind(s, event.KindTest)
	if len(tests) != 3 {
		t.Fatalf("factory cases duplicated or merged: %+v", tests)
	}
	counts := make(map[string]int)
	var failure *engine.Node
	for _, node := range tests {
		if node.Name != "case" || node.Location == nil || node.Location.File != filepath.Join(dir, "helper.ts") || node.Location.Line != 2 {
			t.Fatalf("factory case source metadata: %+v", node)
		}
		suite := s.Get(node.ParentID)
		if suite == nil || suite.Kind != event.KindSuite || suite.Name != "shared" || suite.Location == nil || suite.Location.File != filepath.Join(dir, "helper.ts") || suite.Location.Line != 2 {
			t.Fatalf("factory case lost its helper suite: case=%+v suite=%+v", node, suite)
		}
		file := s.Get(suite.ParentID)
		if file == nil || file.Kind != event.KindFile || file.Location == nil {
			t.Fatalf("factory suite has no owning file: %+v", suite)
		}
		owner := filepath.Base(file.Location.File)
		counts[owner]++
		if node.Status == event.StatusFail {
			failure = node
			if owner != "a.test.ts" {
				t.Fatalf("failure attributed to %s instead of a.test.ts", owner)
			}
		} else if node.Status != event.StatusPass {
			t.Fatalf("unexpected factory result: %+v", node)
		}
	}
	if counts["a.test.ts"] != 2 || counts["b.test.ts"] != 1 || failure == nil {
		t.Fatalf("incorrect cross-file ownership: counts=%v failure=%+v", counts, failure)
	}
	if loc, ok := a.Locate(failure.ID); !ok || loc.File != filepath.Join(dir, "helper.ts") || loc.Line != 2 {
		t.Fatalf("failed factory source lookup: %+v, found=%v", loc, ok)
	}

	// Identical names and source lines must retain their identities both when
	// replaying all entrypoints and when only the failed owner's file runs.
	before := collectNodes(s)
	repeated := engine.New()
	if err := a.Run(ctx, dir, adapter.Selection{}, repeated.Apply); err != nil {
		t.Fatal(err)
	}
	after := collectNodes(repeated)
	if len(before) != len(after) {
		t.Fatalf("full rerun changed node count: %d -> %d", len(before), len(after))
	}
	for id, node := range before {
		if got := after[id]; got == nil || got.Kind != node.Kind || got.ParentID != node.ParentID || got.Status != node.Status {
			t.Fatalf("full rerun changed identity or outcome: before=%+v after=%+v", node, got)
		}
	}
	selected := engine.New()
	if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: []string{failure.ID}}, selected.Apply); err != nil {
		t.Fatalf("selected collapsed factory: %v", err)
	}
	if sum := selected.Summary(); sum.Total != 2 || sum.Passed != 1 || sum.Failed != 1 || sum.Errored != 0 {
		t.Fatalf("selected case did not rerun its owning entrypoint: %+v", sum)
	}
	for id, node := range collectNodes(selected) {
		original := before[id]
		if original == nil || node.ParentID != original.ParentID || node.Status != original.Status {
			t.Fatalf("selected rerun changed factory identity: selected=%+v original=%+v", node, original)
		}
		if node.Kind == event.KindFile && (node.Location == nil || node.Location.File != filepath.Join(dir, "a.test.ts")) {
			t.Fatalf("selected case executed the wrong file: %+v", node)
		}
	}
	if got := selected.Get(failure.ID); got == nil || got.Status != event.StatusFail {
		t.Fatalf("selected rerun lost original failing case: %+v", got)
	}
	started := ownershipFailedRerun(t, ctx, a, s, dir)
	for _, node := range tests {
		suite := s.Get(node.ParentID)
		file := s.Get(suite.ParentID)
		want := file.Location.File == filepath.Join(dir, "a.test.ts")
		if started[node.ID] != want {
			t.Fatalf("runner failed selection used wrong owner for %+v: started=%v", node, started)
		}
	}
	if sum := s.Summary(); sum.Total != 3 || sum.Passed != 2 || sum.Failed != 1 || sum.Errored != 0 {
		t.Fatalf("failed rerun changed collapsed factory results: %+v", sum)
	}
}

func TestRealBunImportedTestFilenameOutsideRootOwnership(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	writeBunFiles(t, dir, map[string]string{
		"bunfig.toml": "[test]\nroot = 'tests'\n",
		"support/factory.test.ts": "import {test, expect} from 'bun:test';\n" +
			"test('outside-root helper', () => expect(1).toBe(1));\n",
		"tests/main.test.ts": "import '../support/factory.test';\n" +
			"import {test, expect} from 'bun:test';\n" +
			"test('entry sibling', () => expect(2).toBe(2));\n",
	})
	a := New()
	s := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, dir, s.Apply); err != nil {
		t.Fatal(err)
	}
	if files := ownershipNodesOfKind(s, event.KindFile); len(files) != 1 || files[0].Location == nil || files[0].Location.File != filepath.Join(dir, "tests/main.test.ts") {
		t.Fatalf("discovery ignored configured test root: %+v", files)
	}
	if err := a.Run(ctx, dir, adapter.Selection{}, s.Apply); err != nil {
		t.Fatal(err)
	}
	if sum := s.Summary(); sum.Total != 2 || sum.Passed != 2 || sum.Errored != 0 {
		t.Fatalf("test-shaped imported helper duplicated leaves: %+v", sum)
	}
	leaf := named(t, s, "outside-root helper")
	source := filepath.Join(dir, "support/factory.test.ts")
	if leaf.Location == nil || leaf.Location.File != source || leaf.Location.Line != 2 {
		t.Fatalf("imported test-shaped helper source: %+v", leaf.Location)
	}
	if loc, ok := a.Locate(leaf.ID); !ok || loc.File != source || loc.Line != 2 {
		t.Fatalf("imported test-shaped helper lookup: %+v, found=%v", loc, ok)
	}
	files := ownershipNodesOfKind(s, event.KindFile)
	if len(files) != 1 || files[0].Location == nil || files[0].Location.File != filepath.Join(dir, "tests/main.test.ts") || leaf.ParentID != files[0].ID {
		t.Fatalf("filename pattern overrode runtime ownership: leaf=%+v files=%+v", leaf, files)
	}
	selected := engine.New()
	if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: []string{leaf.ID}}, selected.Apply); err != nil {
		t.Fatalf("selected original helper leaf: %v", err)
	}
	if sum := selected.Summary(); sum.Total != 2 || sum.Passed != 2 || sum.Errored != 0 {
		t.Fatalf("selected helper ran helper alone instead of main: %+v", sum)
	}
	if got := named(t, selected, "outside-root helper"); got.ID != leaf.ID || got.Status != event.StatusPass {
		t.Fatalf("selected helper identity changed: original=%+v selected=%+v", leaf, got)
	}
	if got := named(t, selected, "entry sibling"); got.ID != named(t, s, "entry sibling").ID || got.Status != event.StatusPass {
		t.Fatalf("selected helper omitted its entry sibling or changed identity: %+v", got)
	}
	if files := ownershipNodesOfKind(selected, event.KindFile); len(files) != 1 || files[0].ID != leaf.ParentID {
		t.Fatalf("selected helper created a phantom root: %+v", files)
	}
}

func TestRealBunEmptyImportedDescribeOwnership(t *testing.T) {
	requireBun(t)
	for _, sibling := range []bool{false, true} {
		t.Run(map[bool]string{false: "empty-only", true: "with-passing-sibling"}[sibling], func(t *testing.T) {
			dir := ownershipProject(t)
			entry := "import './helper';\n"
			if sibling {
				entry += "import {test, expect} from 'bun:test';\ntest('real sibling', () => expect(1).toBe(1));\n"
			}
			writeBunFiles(t, dir, map[string]string{
				"helper.ts":    "import {describe} from 'bun:test';\ndescribe('empty', () => {});\n",
				"main.test.ts": entry,
			})
			a := New()
			s := engine.New()
			ctx := runContext(t)
			if err := a.Discover(ctx, dir, s.Apply); err != nil {
				t.Fatal(err)
			}
			if err := a.Run(ctx, dir, adapter.Selection{}, s.Apply); err != nil {
				t.Fatalf("empty helper describe is not a reporting failure: %v", err)
			}
			wantTests := 0
			if sibling {
				wantTests = 1
				if node := named(t, s, "real sibling"); node.Status != event.StatusPass {
					t.Fatalf("real sibling did not pass: %+v", node)
				}
			}
			if tests := ownershipNodesOfKind(s, event.KindTest); len(tests) != wantTests {
				t.Fatalf("empty describe fabricated a test or runtime diagnostic: %+v", tests)
			}
			for _, node := range collectNodes(s) {
				if node.Status == event.StatusError || node.Status == event.StatusRunning || node.Failure != nil {
					t.Fatalf("empty helper left an error or running node: %+v", node)
				}
			}
			if files := ownershipNodesOfKind(s, event.KindFile); len(files) != 1 || files[0].Location == nil || files[0].Location.File != filepath.Join(dir, "main.test.ts") {
				t.Fatalf("empty helper created a phantom file root: %+v", files)
			}
		})
	}
}

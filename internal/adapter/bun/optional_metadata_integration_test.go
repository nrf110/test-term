package bun

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
)

func TestRealBunOptionalDeclarationMetadataAndSelectedRerun(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	failPath := filepath.Join(t.TempDir(), "fail")
	if err := os.WriteFile(failPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	source := fmt.Sprintf(`import {describe,test,expect} from 'bun:test';
import {existsSync} from 'node:fs';
const failPath = %q;
describe('concise', () => test('source-less pass', () => expect(1).toBe(1)));
describe('transition suite', () => test('source-less transition', () => {
  if (existsSync(failPath)) expect(1).toBe(2);
}));
describe('', () => {
  test('', () => {});
  describe('named inside empty', () => test('nested source-less', () => {}));
});
test('sibling', () => {});
`, failPath)
	writeBunFiles(t, dir, map[string]string{
		"main.test.ts":  source,
		"other.test.ts": "import {test} from 'bun:test';\ntest('unrelated', () => {});\n",
	})
	a := New()
	ctx := runContext(t)
	first := engine.New()
	if err := a.Discover(ctx, dir, first.Apply); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(ctx, dir, adapter.Selection{}, first.Apply); err != nil {
		t.Fatal(err)
	}
	if first.Get(runtimeID) != nil {
		t.Fatalf("optional metadata created runtime diagnostic: %+v", first.Get(runtimeID))
	}
	if summary := first.Summary(); summary.Total != 6 || summary.Passed != 5 || summary.Failed != 1 || summary.Errored != 0 {
		t.Fatalf("optional metadata outcomes: %+v", summary)
	}
	var emptyTest, emptySuite *engine.Node
	for _, node := range collectNodes(first) {
		if node.Name == "" && node.Kind == event.KindTest {
			emptyTest = node
		}
		if node.Name == "" && node.Kind == event.KindSuite {
			emptySuite = node
		}
	}
	if emptyTest == nil || emptySuite == nil || emptyTest.ParentID != emptySuite.ID || emptyTest.Status != event.StatusPass {
		t.Fatalf("unnamed declarations lost their hierarchy: %+v", collectNodes(first))
	}
	pass := named(t, first, "source-less pass")
	parent := first.Get(pass.ParentID)
	if pass.Status != event.StatusPass || parent == nil || parent.Name != "concise" {
		t.Fatalf("concise declaration lost its outcome or parent: %+v", pass)
	}
	if pass.Location == nil {
		if loc, ok := a.Locate(pass.ID); ok {
			t.Fatalf("invented source for concise declaration: %+v", loc)
		}
	}
	failure := named(t, first, "source-less transition")
	if failure.Status != event.StatusFail || failure.Failure == nil || len(failure.Failure.Frames) == 0 {
		t.Fatalf("source-less failure lost its user frame: %+v", failure)
	}
	mainFile := filepath.Join(dir, "main.test.ts")
	if loc, ok := a.Locate(failure.ID); !ok || loc.File != mainFile || loc.Line != 6 {
		t.Fatalf("failure source lookup: %+v found=%v", loc, ok)
	}
	if err := os.Remove(failPath); err != nil {
		t.Fatal(err)
	}
	second := engine.New()
	if err := a.Run(ctx, dir, adapter.Selection{}, second.Apply); err != nil {
		t.Fatal(err)
	}
	before, after := collectNodes(first), collectNodes(second)
	if len(before) != len(after) {
		t.Fatalf("rerun duplicated or dropped declarations: before=%d after=%d", len(before), len(after))
	}
	for id, node := range before {
		got := after[id]
		if got == nil || got.Name != node.Name || got.Kind != node.Kind || got.ParentID != node.ParentID || !reflect.DeepEqual(got.Location, node.Location) {
			t.Fatalf("rerun changed identity/hierarchy/source for %s: before=%+v after=%+v", id, node, got)
		}
	}
	if summary := second.Summary(); summary.Total != 6 || summary.Passed != 6 || summary.Failed != 0 || summary.Errored != 0 {
		t.Fatalf("rerun did not clear ordinary failure: %+v", summary)
	}
	recovered := second.Get(failure.ID)
	if recovered.Failure != nil {
		t.Fatalf("passing rerun retained failure: %+v", recovered)
	}
	loc, ok := a.Locate(failure.ID)
	if recovered.Location == nil {
		if ok {
			t.Fatalf("passing source-less rerun retained stale failure location: %+v", loc)
		}
	} else if !ok || loc != *recovered.Location {
		t.Fatalf("passing rerun did not restore known declaration source: %+v found=%v", loc, ok)
	}
	selected := engine.New()
	if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: []string{pass.ID}}, selected.Apply); err != nil {
		t.Fatal(err)
	}
	if selected.Get("bun:other.test.ts") != nil {
		t.Fatal("source-less selection ran unrelated entrypoint")
	}
	if summary := selected.Summary(); summary.Total != 5 || summary.Passed != 5 || summary.Errored != 0 {
		t.Fatalf("source-less selection did not execute owning file: %+v", summary)
	}
	for id, node := range after {
		if node.Kind == event.KindTest && node.Name != "unrelated" {
			if got := selected.Get(id); got == nil || got.Status != event.StatusPass {
				t.Fatalf("selection changed or omitted original identity %s: %+v", id, got)
			}
		}
	}
}

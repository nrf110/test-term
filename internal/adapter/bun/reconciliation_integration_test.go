package bun

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
)

func TestRealBunAnonymousAndExplicitUnnamedDescribeScopes(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	writeBunFiles(t, dir, map[string]string{
		"anonymous.test.ts": `import {describe,test} from 'bun:test';
describe(() => {
  test('anonymous child', () => {});
  describe('named inside anonymous', () => {
    describe(() => {
      test('nested anonymous child', () => {});
    });
  });
  describe('(unnamed)', () => {
    test('explicit child inside anonymous', () => {});
  });
});
describe('(unnamed)', () => {
  test('explicit child', () => {});
  describe(() => {
    test('anonymous inside explicit', () => {});
  });
});
`,
	})
	session := engine.New()
	if err := New().Run(runContext(t), dir, adapter.Selection{}, session.Apply); err != nil {
		t.Fatal(err)
	}
	if node := session.Get(runtimeID); node != nil {
		t.Fatalf("anonymous scope produced runtime diagnostic: %+v", node)
	}
	for _, name := range []string{"anonymous child", "nested anonymous child", "explicit child inside anonymous", "explicit child", "anonymous inside explicit"} {
		node := named(t, session, name)
		parent := session.Get(node.ParentID)
		if node.Status != event.StatusPass || parent == nil || parent.Kind != event.KindSuite || parent.Name != "(unnamed)" {
			t.Fatalf("native scope lost live hierarchy for %q: node=%+v parent=%+v", name, node, parent)
		}
	}
	anonymous := named(t, session, "anonymous child")
	explicit := named(t, session, "explicit child")
	if anonymous.ParentID == explicit.ParentID {
		t.Fatalf("anonymous and explicitly named scopes were conflated: %+v %+v", anonymous, explicit)
	}
	if summary := session.Summary(); summary.Total != 5 || summary.Passed != 5 || summary.Errored != 0 {
		t.Fatalf("anonymous scope outcomes: %+v", summary)
	}
}

func TestRealBunNearest64DescribeScopes(t *testing.T) {
	requireBun(t)
	for _, anonymous := range []bool{false, true} {
		t.Run(fmt.Sprintf("anonymous-%v", anonymous), func(t *testing.T) {
			dir := ownershipProject(t)
			var source strings.Builder
			source.WriteString("import {describe,test} from 'bun:test';\n")
			for depth := 1; depth <= 65; depth++ {
				if anonymous && (depth == 2 || depth == 40) {
					source.WriteString("describe(() => {\n")
				} else {
					fmt.Fprintf(&source, "describe('scope%d', () => {\n", depth)
				}
			}
			source.WriteString("test('deep child', () => {});\n")
			source.WriteString(strings.Repeat("});\n", 65))
			writeBunFiles(t, dir, map[string]string{"deep.test.ts": source.String()})
			session := engine.New()
			if err := New().Run(runContext(t), dir, adapter.Selection{}, session.Apply); err != nil {
				t.Fatal(err)
			}
			if node := session.Get(runtimeID); node != nil {
				t.Fatalf("deep scope produced runtime diagnostic: %+v", node)
			}
			node := named(t, session, "deep child")
			if node.Status != event.StatusPass {
				t.Fatalf("deep child outcome: %+v", node)
			}
			for depth := 65; depth > 0; depth-- {
				parent := session.Get(node.ParentID)
				want := fmt.Sprintf("scope%d", depth)
				if anonymous && (depth == 2 || depth == 40) {
					want = "(unnamed)"
				}
				if parent == nil || parent.Kind != event.KindSuite || parent.Name != want || parent.Status != event.StatusPass {
					t.Fatalf("native full hierarchy lost at depth %d: %+v", depth, parent)
				}
				node = parent
			}
			if file := session.Get(node.ParentID); file == nil || file.Kind != event.KindFile {
				t.Fatalf("deep hierarchy no longer rooted in entrypoint: %+v", file)
			}
		})
	}
}

func TestRealBunControlCharacterEntrypointReportIdentity(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	writeBunFiles(t, dir, map[string]string{
		"control\x01.test.ts": "import {test} from 'bun:test';\ntest('control filename', () => {});\n",
		"control.test.ts":     "import {test} from 'bun:test';\ntest('plain filename', () => {});\n",
		"&#1;control.test.ts": "import {test} from 'bun:test';\ntest('entity-looking filename', () => {});\n",
	})
	a := New()
	session := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, dir, session.Apply); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(ctx, dir, adapter.Selection{}, session.Apply); err != nil {
		t.Fatal(err)
	}
	if node := session.Get(runtimeID); node != nil {
		t.Fatalf("control filename produced runtime diagnostic: %+v", node)
	}
	for name, file := range map[string]string{
		"control filename":        "control\x01.test.ts",
		"plain filename":          "control.test.ts",
		"entity-looking filename": "&#1;control.test.ts",
	} {
		node := named(t, session, name)
		loc, ok := a.Locate(node.ID)
		if node.Status != event.StatusPass || node.ParentID != "bun:"+file || !ok || loc.File != filepath.Join(dir, file) {
			t.Fatalf("filename escaped into a different source/entrypoint: node=%+v location=%+v found=%v", node, loc, ok)
		}
	}
}

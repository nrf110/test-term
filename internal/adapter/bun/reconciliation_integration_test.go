package bun

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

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

func TestRealBunDeepSharedLineageTargets(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	writeBunFiles(t, dir, map[string]string{
		"deep-counts.test.ts": `import {describe,test} from 'bun:test';
function register(n) { for (let i = 0; i < n; i++) test('same', () => {}); }
function nest(n, k, done) {
  if (!n) return done();
  const next = () => nest(n - 1, k - 1, done);
  if (k > 0) describe('(unnamed)', next);
  else describe(next);
}
nest(15, 15, () => {
  nest(15, 1, () => register(2));
  nest(15, 0, () => register(1));
});
`,
	})
	session := engine.New()
	if err := New().Run(runContext(t), dir, adapter.Selection{}, session.Apply); err != nil {
		t.Fatal(err)
	}
	if summary := session.Summary(); summary.Total != 3 || summary.Passed != 3 || summary.Errored != 0 {
		t.Fatalf("deep coupled native report outcomes: %+v", summary)
	}
	parents := make(map[string]int)
	for _, node := range collectNodes(session) {
		if node.Kind != event.KindTest {
			continue
		}
		if node.Name != "same" || node.Status != event.StatusPass || node.Location == nil || node.Location.File != filepath.Join(dir, "deep-counts.test.ts") || node.Location.Line != 2 {
			t.Fatalf("deep coupled report changed native test identity/outcome: %+v", node)
		}
		parents[node.ParentID]++
		for depth := range 30 {
			parent := session.Get(node.ParentID)
			if parent == nil || parent.Kind != event.KindSuite || parent.Name != "(unnamed)" || parent.Status != event.StatusPass {
				t.Fatalf("deep coupled report lost live hierarchy at depth %d: %+v", depth, parent)
			}
			node = parent
		}
		if file := session.Get(node.ParentID); file == nil || file.Kind != event.KindFile {
			t.Fatalf("deep coupled report lost entrypoint: %+v", file)
		}
	}
	if len(parents) != 2 {
		t.Fatalf("deep coupled report merged separate native branches: %+v", parents)
	}
	for _, count := range parents {
		if count != 1 && count != 2 {
			t.Fatalf("deep coupled report changed sibling capacities: %+v", parents)
		}
	}
}

func TestRealBunControlCharacterEntrypointReportIdentity(t *testing.T) {
	requireBun(t)
	if runtime.GOOS == "windows" {
		t.Skip("control characters are not legal Windows filename components")
	}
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

func TestRealBunControlScopeHierarchyWithLostInspectorTail(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	writeBunFiles(t, dir, map[string]string{
		"helper.ts": `import {test,expect} from 'bun:test';
export function declare(fail: boolean) { test('same', () => { expect(fail).toBe(false); }); }
`,
		"control.test.ts": `import {describe} from 'bun:test';
import {declare} from './helper';
describe('\0\0\0\0', () => declare(false));
describe('\0', () => {
  describe('\0', () => {
    describe('\0', () => declare(true));
  });
});
`,
	})
	captured, data, live := captureReconciliationRun(t, dir)
	if err := captured.reconcile(data); err != nil {
		t.Fatal(err)
	}
	if summary := live.Summary(); summary.Total != 2 || summary.Passed != 1 || summary.Failed != 1 || summary.Errored != 0 {
		t.Fatalf("native control-scope capture: %+v", summary)
	}

	// Replay the producer's declarations and XML with the entire terminal tail
	// absent. Equal file/title/helper-line cannot identify these cases; only
	// their distinct XML scope components can repair the outcomes.
	repaired := engine.New()
	replay := newRunParser(dir, repaired.Apply)
	enterFile(t, replay, filepath.Join(dir, "control.test.ts"))
	for _, record := range captured.declarations {
		found := *record.found
		if found.URL == "" {
			found.URL = captured.scripts[found.ScriptID]
		}
		data, err := json.Marshal(struct {
			Method string      `json:"method"`
			Params foundRecord `json:"params"`
		}{"TestReporter.found", found})
		if err != nil {
			t.Fatal(err)
		}
		feed(t, replay, time.Unix(100, 0), string(data))
	}
	if err := replay.reconcile(data); err != nil {
		t.Fatal(err)
	}
	for id, node := range collectNodes(live) {
		got := repaired.Get(id)
		if got == nil || got.Name != node.Name || got.Kind != node.Kind || got.ParentID != node.ParentID || got.Status != node.Status {
			t.Fatalf("native control hierarchy/outcome changed after missing tail: captured=%+v repaired=%+v", node, got)
		}
	}
	if summary := repaired.Summary(); summary.Total != 2 || summary.Passed != 1 || summary.Failed != 1 || summary.Errored != 0 || replay.running() || replay.unresolved() {
		t.Fatalf("native control scopes were conflated after missing tail: %+v", summary)
	}
}

func TestRealBunFocusedDuplicateDeclarations(t *testing.T) {
	requireBun(t)
	// Bun rejects .only in CI mode. This test deliberately exercises its normal
	// focused-run behavior and cannot run in parallel with environment changes.
	t.Setenv("CI", "false")
	dir := ownershipProject(t)
	writeBunFiles(t, dir, map[string]string{
		"a.test.ts": "import {test} from 'bun:test';\nfor(let i=0;i<2;i++){if(i===0)test.only('same',()=>{});else test('same',()=>{});}\n",
	})
	a := New()
	session := engine.New()
	if err := a.Discover(runContext(t), dir, session.Apply); err != nil {
		t.Fatal(err)
	}
	executed := childIdentity("bun:a.test.ts", "test", "same", 2, 1)
	omitted := childIdentity("bun:a.test.ts", "test", "same", 2, 2)
	var firstIDs map[string]bool
	for attempt := range 2 {
		if err := a.Run(runContext(t), dir, adapter.Selection{}, session.Apply); err != nil {
			t.Fatalf("focused attempt %d: %v", attempt+1, err)
		}
		if node := session.Get(runtimeID); node != nil {
			t.Fatalf("focused run produced runtime diagnostic: %+v", node)
		}
		for id, want := range map[string]event.Status{executed: event.StatusPass, omitted: event.StatusSkip} {
			node := session.Get(id)
			if node == nil || node.Status != want || node.ParentID != "bun:a.test.ts" || node.Location == nil || node.Location.Line != 2 {
				t.Fatalf("focused declaration identity/outcome for %s: %+v, want %s", id, node, want)
			}
		}
		if summary := session.Summary(); summary.Total != 2 || summary.Passed != 1 || summary.Skipped != 1 || summary.Errored != 0 || summary.Failed != 0 {
			t.Fatalf("focused attempt %d summary: %+v", attempt+1, summary)
		}
		ids := make(map[string]bool)
		for id := range collectNodes(session) {
			ids[id] = true
		}
		if attempt == 0 {
			firstIDs = ids
		} else {
			if len(ids) != len(firstIDs) {
				t.Fatalf("focused rerun added nodes: before=%v after=%v", firstIDs, ids)
			}
			for id := range firstIDs {
				if !ids[id] {
					t.Fatalf("focused rerun lost stable identity %s", id)
				}
			}
		}
	}
}

func captureReconciliationRun(t *testing.T, dir string) (*runParser, []byte, *engine.Session) {
	t.Helper()
	reportPath := filepath.Join(t.TempDir(), "results.xml")
	live := engine.New()
	captured := newRunParser(dir, live.Apply)
	captured.ownerPrefix = "__tt_reconciliation_capture:"
	ctx := runContext(t)
	childCtx, cancel := context.WithCancel(ctx)
	ioCtx, stopIO := context.WithCancel(context.Background())
	r := &inspectorRun{
		parser: captured, emit: live.Apply, events: make(chan inspectorEvent, 256),
		ioCtx: ioCtx, stopIO: stopIO, cancel: cancel,
	}
	cmd := exec.CommandContext(childCtx, "bun", "test", "--inspect-wait=127.0.0.1:0", "--reporter=junit", "--reporter-outfile="+reportPath, "--preload="+ownershipObserver(t, r))
	cmd.Dir = dir
	if err := r.start(cmd); err != nil {
		cancel()
		stopIO()
		t.Fatal(err)
	}
	defer r.close()
	startup, stopStartup := context.WithTimeout(ctx, 10*time.Second)
	defer stopStartup()
	if err := r.initialize(startup); err != nil {
		t.Fatal(err)
	}
	stopStartup()
	if err := r.run(ctx); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	return captured, data, live
}

func TestRealBunSharedUnnamedSuiteEvidenceWithLostInspectorTail(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	writeBunFiles(t, dir, map[string]string{
		"shared.test.ts": `import {describe,test,expect} from 'bun:test';
describe('(unnamed)', () => { a(true); b(); });
describe(() => { a(false); });



function a(fail: boolean) {
  test('a', () => { expect(fail).toBe(false); }); }
function b() { test('b', () => {}); }
`,
	})
	captured, data, live := captureReconciliationRun(t, dir)
	if err := captured.reconcile(data); err != nil {
		t.Fatal(err)
	}
	if summary := live.Summary(); summary.Total != 3 || summary.Passed != 2 || summary.Failed != 1 || summary.Errored != 0 {
		t.Fatalf("native shared-suite capture: %+v", summary)
	}
	repaired := engine.New()
	replay := newRunParser(dir, repaired.Apply)
	enterFile(t, replay, filepath.Join(dir, "shared.test.ts"))
	for _, record := range captured.declarations {
		found := *record.found
		if found.URL == "" {
			found.URL = captured.scripts[found.ScriptID]
		}
		message, err := json.Marshal(struct {
			Method string      `json:"method"`
			Params foundRecord `json:"params"`
		}{"TestReporter.found", found})
		if err != nil {
			t.Fatal(err)
		}
		feed(t, replay, time.Unix(100, 0), string(message))
	}
	if err := replay.reconcile(data); err != nil {
		t.Fatal(err)
	}
	for id, node := range collectNodes(live) {
		got := repaired.Get(id)
		if got == nil || got.ParentID != node.ParentID || got.Name != node.Name || got.Kind != node.Kind || got.Status != node.Status {
			t.Fatalf("shared-suite source/parent/outcome changed after lost tail: captured=%+v repaired=%+v", node, got)
		}
	}
	for _, want := range []struct {
		suiteLine int
		name      string
		line      int
		status    event.Status
	}{
		{2, "a", 8, event.StatusFail},
		{2, "b", 9, event.StatusPass},
		{3, "a", 8, event.StatusPass},
	} {
		parent := childIdentity("bun:shared.test.ts", "suite", "(unnamed)", want.suiteLine, 1)
		node := repaired.Get(childIdentity(parent, "test", want.name, want.line, 1))
		if node == nil || node.Status != want.status || node.ParentID != parent || node.Location == nil || node.Location.File != filepath.Join(dir, "shared.test.ts") || node.Location.Line != want.line {
			t.Fatalf("native shared-suite evidence did not prove exact owner: %+v, want %+v", node, want)
		}
	}
}

func TestRealBunExternalPrefixRootAndSelectedFiles(t *testing.T) {
	requireBun(t)
	for _, externalName := range []string{"project-other", "other"} {
		t.Run(externalName, func(t *testing.T) {
			base := ownershipProject(t)
			dir := filepath.Join(base, "project")
			external := filepath.Join(base, externalName)
			controlFile := "control&.test.ts"
			if runtime.GOOS != "windows" {
				controlFile = "control\x01&.test.ts"
			}
			writeBunFiles(t, dir, map[string]string{
				"bunfig.toml":   "[test]\nroot = '../" + externalName + "'\n",
				"local.test.ts": "import {test} from 'bun:test'; test('not in configured root', () => {});\n",
			})
			writeBunFiles(t, external, map[string]string{
				"outside.test.ts": "import {test} from 'bun:test';\ntest('outside', () => {});\n",
				controlFile:       "import {test} from 'bun:test';\ntest('outside control', () => {});\n",
			})
			a := New()
			session := engine.New()
			if err := a.Discover(runContext(t), dir, session.Apply); err != nil {
				t.Fatal(err)
			}
			if err := a.Run(runContext(t), dir, adapter.Selection{}, session.Apply); err != nil {
				t.Fatalf("configured external-root run: %v", err)
			}
			if node := session.Get(runtimeID); node != nil {
				t.Fatalf("external report prefix produced diagnostic: %+v", node)
			}
			if summary := session.Summary(); summary.Total != 2 || summary.Passed != 2 || summary.Errored != 0 {
				t.Fatalf("external root outcomes: %+v", summary)
			}
			for name, file := range map[string]string{"outside": "outside.test.ts", "outside control": controlFile} {
				node := named(t, session, name)
				fileID := "bun:../" + externalName + "/" + file
				wantFile := filepath.Join(external, file)
				loc, ok := a.Locate(node.ID)
				if node.ParentID != fileID || node.Location == nil || node.Location.File != wantFile || !ok || loc.File != wantFile {
					t.Fatalf("native report prefix changed physical ownership/navigation: node=%+v loc=%+v found=%v", node, loc, ok)
				}
				selected := engine.New()
				if err := a.Run(runContext(t), dir, adapter.Selection{NodeIDs: []string{node.ID}}, selected.Apply); err != nil {
					t.Fatalf("selected external file: %v", err)
				}
				if diagnostic := selected.Get(runtimeID); diagnostic != nil {
					t.Fatalf("selected external report produced diagnostic: %+v", diagnostic)
				}
				if summary := selected.Summary(); summary.Total != 1 || summary.Passed != 1 || summary.Errored != 0 {
					t.Fatalf("selected external file broadened or lost outcome: %+v", summary)
				}
				got := selected.Get(node.ID)
				if got == nil || got.Status != event.StatusPass || got.ParentID != fileID || got.Location == nil || got.Location.File != wantFile {
					t.Fatalf("selected external file lost stable source identity: %+v", got)
				}
			}
		})
	}
}

func TestRealBunCompletedSharedUnnamedEvidenceWithLostInspectorTail(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	writeBunFiles(t, dir, map[string]string{
		"shared.test.ts": `import {describe,test,expect} from 'bun:test';
function cases(fail: boolean) {
  test.concurrent('a', () => { expect(fail).toBe(false); });
  test.concurrent('b', async () => { await Bun.sleep(50); expect(fail).toBe(false); });
}
describe('(unnamed)', () => cases(true));
describe(() => cases(false));
`,
	})
	captured, data, live := captureReconciliationRun(t, dir)
	if err := captured.reconcile(data); err != nil {
		t.Fatal(err)
	}
	if summary := live.Summary(); summary.Total != 4 || summary.Passed != 2 || summary.Failed != 2 || summary.Errored != 0 {
		t.Fatalf("native completed shared-suite capture: %+v", summary)
	}
	repaired := engine.New()
	replay := newRunParser(dir, repaired.Apply)
	enterFile(t, replay, filepath.Join(dir, "shared.test.ts"))
	now := time.Unix(100, 0)
	for _, record := range captured.declarations {
		found := *record.found
		if found.URL == "" {
			found.URL = captured.scripts[found.ScriptID]
		}
		message, err := json.Marshal(struct {
			Method string      `json:"method"`
			Params foundRecord `json:"params"`
		}{"TestReporter.found", found})
		if err != nil {
			t.Fatal(err)
		}
		feed(t, replay, now, string(message))
	}
	// Preserve the immediate a results, but lose both delayed b terminals.
	// They share declaration keys and inspector ancestry; a's completed
	// statuses must prove the common suite's include/omit choice for b too.
	completed := make(map[string]event.Event)
	for _, record := range captured.declarations {
		if record.kind != event.KindTest {
			continue
		}
		feed(t, replay, now, fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, record.found.ID))
		if record.found.Name != "a" {
			continue
		}
		result := captured.terminal[record.stableID]
		if result.Status.Failing() {
			message, err := json.Marshal(map[string]any{
				"method": "LifecycleReporter.error",
				"params": map[string]any{"message": result.Failure.Message},
			})
			if err != nil {
				t.Fatal(err)
			}
			feed(t, replay, now, string(message))
		}
		feed(t, replay, now.Add(125*time.Millisecond),
			fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":%d,"status":%q}}`, record.found.ID, result.Status))
		completed[record.stableID] = replay.terminal[record.stableID]
	}
	if err := replay.reconcile(data); err != nil {
		t.Fatal(err)
	}
	for id, node := range collectNodes(live) {
		got := repaired.Get(id)
		if got == nil || got.ParentID != node.ParentID || got.Name != node.Name || got.Kind != node.Kind || got.Status != node.Status || !reflect.DeepEqual(got.Location, node.Location) {
			t.Fatalf("completed shared-suite evidence lost native identity/outcome: captured=%+v repaired=%+v", node, got)
		}
	}
	for id, result := range completed {
		if !reflect.DeepEqual(replay.terminal[id], result) {
			t.Fatalf("completed a detail/duration changed: before=%+v after=%+v", result, replay.terminal[id])
		}
	}
	if summary := repaired.Summary(); summary.Total != 4 || summary.Passed != 2 || summary.Failed != 2 || summary.Errored != 0 || replay.running() || replay.unresolved() {
		t.Fatalf("completed shared-suite evidence did not recover b outcomes: %+v", summary)
	}
}

func TestRealBunSharedSuiteCountEvidenceWithLostInspectorTail(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	writeBunFiles(t, dir, map[string]string{
		"counts.test.ts": `import {describe,test} from 'bun:test';
function register(n, fail) { for(let i=0;i<n;i++) test('same',()=>{if(fail)throw new Error('one failure');}); }
describe(()=>register(2,false));
describe('(unnamed)',()=>register(1,true));
`,
	})
	captured, data, live := captureReconciliationRun(t, dir)
	if err := captured.reconcile(data); err != nil {
		t.Fatal(err)
	}
	if summary := live.Summary(); summary.Total != 3 || summary.Passed != 2 || summary.Failed != 1 || summary.Errored != 0 {
		t.Fatalf("native shared-suite count capture: %+v", summary)
	}
	repaired := engine.New()
	replay := newRunParser(dir, repaired.Apply)
	enterFile(t, replay, filepath.Join(dir, "counts.test.ts"))
	now := time.Unix(100, 0)
	firstTest := 0
	for _, record := range captured.declarations {
		found := *record.found
		if found.URL == "" {
			found.URL = captured.scripts[found.ScriptID]
		}
		message, err := json.Marshal(struct {
			Method string      `json:"method"`
			Params foundRecord `json:"params"`
		}{"TestReporter.found", found})
		if err != nil {
			t.Fatal(err)
		}
		feed(t, replay, now, string(message))
		if firstTest == 0 && record.kind == event.KindTest {
			firstTest = found.ID
		}
	}
	feed(t, replay, now, fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, firstTest))
	if err := replay.reconcile(data); err != nil {
		t.Fatal(err)
	}
	for id, node := range collectNodes(live) {
		got := repaired.Get(id)
		if got == nil || got.ParentID != node.ParentID || got.Name != node.Name || got.Kind != node.Kind || got.Status != node.Status || !reflect.DeepEqual(got.Location, node.Location) {
			t.Fatalf("count evidence changed native identity/outcome after lost tail: captured=%+v repaired=%+v", node, got)
		}
	}
	if summary := repaired.Summary(); summary.Total != 3 || summary.Passed != 2 || summary.Failed != 1 || summary.Errored != 0 || replay.running() || replay.unresolved() {
		t.Fatalf("shared-suite counts did not repair pass/pass/fail: %+v", summary)
	}
}

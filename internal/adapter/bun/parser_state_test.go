package bun

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
)

func TestParserIncrementalDependenciesPreserveDeclarationOrder(t *testing.T) {
	var rec parserRecorder
	p := newRunParser("/PROJECT", rec.emit)
	enterFile(t, p, "/PROJECT/a.test.ts")
	now := time.Unix(100, 0)
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":3,"parentId":1,"name":"case","line":8,"scriptId":"child"}}`,
		`{"method":"TestReporter.start","params":{"id":3}}`,
		`{"method":"TestReporter.end","params":{"id":3,"status":"pass"}}`,
		`{"method":"TestReporter.found","params":{"id":4,"parentId":1,"name":"case","line":8,"url":"/PROJECT/support.ts"}}`,
		`{"method":"TestReporter.end","params":{"id":4,"status":"skip"}}`,
		`{"method":"TestReporter.found","params":{"id":1,"name":"suite","type":"describe","line":2,"scriptId":"parent"}}`,
		`{"method":"TestReporter.found","params":{"id":2,"name":"suite","type":"describe","line":2,"url":"/PROJECT/support.ts"}}`,
		`{"method":"TestReporter.found","params":{"id":5,"parentId":2,"name":"case","line":8,"url":"/PROJECT/support.ts"}}`)
	second := "bun:a.test.ts::suite:suite@2#2::test:case@8#1"
	if e := rec.last(t, event.TypeNodeDiscovered, second); e.ParentID != "bun:a.test.ts::suite:suite@2#2" {
		t.Fatalf("ready duplicate suite did not publish live: %+v", e)
	}
	enterFile(t, p, "/PROJECT/b.test.ts")
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":6,"name":"suite","type":"describe","line":2,"url":"/PROJECT/support.ts"}}`,
		`{"method":"TestReporter.found","params":{"id":7,"parentId":6,"name":"case","line":8,"url":"/PROJECT/support.ts"}}`,
		`{"method":"Debugger.scriptParsed","params":{"scriptId":"parent","url":"/PROJECT/support.ts"}}`)
	firstSuite := "bun:a.test.ts::suite:suite@2#1"
	if e := rec.last(t, event.TypeNodeFinished, firstSuite+"::test:case@8#2"); e.Status != event.StatusSkip {
		t.Fatalf("ready sibling lost declaration-order identity: %+v", e)
	}
	feed(t, p, now.Add(time.Second), `{"method":"Debugger.scriptParsed","params":{"scriptId":"child","url":"/PROJECT/support.ts"}}`)
	first := firstSuite + "::test:case@8#1"
	if e := rec.last(t, event.TypeNodeFinished, first); e.Status != event.StatusPass || e.DurationMs != 0 {
		t.Fatalf("late source lost buffered result: %+v", e)
	}
	if p.files[first] != "/PROJECT/a.test.ts" || p.files["bun:b.test.ts::suite:suite@2#1::test:case@8#1"] != "/PROJECT/b.test.ts" {
		t.Fatalf("dependency wakeup changed entrypoint ownership: %v", p.files)
	}
	seen := make(map[string]bool)
	for _, e := range rec.events {
		if e.Type == event.TypeNodeDiscovered {
			if e.ParentID != "" && !seen[e.ParentID] {
				t.Fatalf("dependency wakeup published child before parent: %+v", e)
			}
			seen[e.NodeID] = true
		}
	}
	if p.unresolved() {
		t.Fatal("ready dependencies remained unresolved")
	}
}

func TestParserRepeatedDeclarationsRefreshNewestSource(t *testing.T) {
	for _, nested := range []bool{false, true} {
		for _, source := range []string{"/PROJECT/second.ts", ""} {
			t.Run(fmt.Sprintf("nested=%v/source=%q", nested, source), func(t *testing.T) {
				s := engine.New()
				p := newRunParser("/PROJECT", s.Apply)
				now := time.Unix(100, 0)
				const runnable = "/PROJECT/repeat.test.ts"
				suiteID := "bun:repeat.test.ts::suite:repeated@2#1"
				leafID := "bun:repeat.test.ts::test:same@4#1"
				locations := map[string]int{leafID: 4}
				if nested {
					leafID = suiteID + "::test:same@4#1"
					locations = map[string]int{suiteID: 2, leafID: 4}
				}
				declare := func(base int, source, script string) {
					t.Helper()
					enterFile(t, p, runnable)
					var parent int
					if nested {
						parent = base
						data, err := json.Marshal(foundRecord{ID: base, URL: source, ScriptID: script, Line: 2, Name: "repeated", Type: "describe"})
						if err != nil {
							t.Fatal(err)
						}
						feed(t, p, now, `{"method":"TestReporter.found","params":`+string(data)+`}`)
					}
					data, err := json.Marshal(foundRecord{ID: base + 1, ParentID: parent, URL: source, ScriptID: script, Line: 4, Name: "same"})
					if err != nil {
						t.Fatal(err)
					}
					feed(t, p, now, `{"method":"TestReporter.found","params":`+string(data)+`}`)
				}
				checkSource := func() {
					t.Helper()
					for id, line := range locations {
						n := s.Get(id)
						if n == nil {
							t.Fatalf("declaration lost stable identity %s", id)
						}
						loc, ok := p.locs[id]
						if source == "" {
							if n.Location != nil || ok {
								t.Fatalf("source-less repeat retained source for %s: node=%+v cache=%+v", id, n.Location, loc)
							}
						} else {
							want := event.Location{File: source, Line: line}
							if n.Location == nil || *n.Location != want || !ok || loc != want {
								t.Fatalf("repeat source for %s: node=%+v cache=%+v; want %+v", id, n.Location, loc, want)
							}
						}
						if p.files[id] != runnable {
							t.Fatalf("source refresh changed runnable ownership for %s: %q", id, p.files[id])
						}
					}
				}
				declare(1, "/PROJECT/first.ts", "")
				feed(t, p, now, `{"method":"TestReporter.start","params":{"id":2}}`)
				feed(t, p, now.Add(125*time.Millisecond), `{"method":"TestReporter.end","params":{"id":2,"status":"fail"}}`)
				// An earlier pass can finish before its source mapping arrives.
				declare(3, "", "older")
				feed(t, p, now, `{"method":"TestReporter.start","params":{"id":4}}`)
				feed(t, p, now.Add(250*time.Millisecond), `{"method":"TestReporter.end","params":{"id":4,"status":"fail"}}`)
				declare(5, source, "")
				checkSource()
				if n := s.Get(leafID); n.Status != event.StatusFail || n.DurationMs != 125 || n.Failure == nil || n.Failure.Message != "Bun test failed" {
					t.Fatalf("rediscovery changed completed result before the next execution: %+v", n)
				}
				if nested {
					if n := s.Get(suiteID); n.Status != event.StatusFail || n.DurationMs != 125 {
						t.Fatalf("suite rediscovery changed descendant aggregate: %+v", n)
					}
				}
				feed(t, p, now, `{"method":"TestReporter.start","params":{"id":6}}`)
				feed(t, p, now.Add(75*time.Millisecond), `{"method":"TestReporter.end","params":{"id":6,"status":"pass"}}`)
				feed(t, p, now, `{"method":"Debugger.scriptParsed","params":{"scriptId":"older","url":"/PROJECT/first.ts"}}`)
				checkSource()
				if n := s.Get(leafID); n.Status != event.StatusPass || n.DurationMs != 75 || n.Failure != nil {
					t.Fatalf("older buffered declaration overwrote the latest completion: %+v", n)
				}
				if sum := s.Summary(); sum.Total != 1 || sum.Passed != 1 || len(collectNodes(s)) != len(locations)+1 {
					t.Fatalf("repeats duplicated declarations or lost latest outcome: %+v", sum)
				}
				if p.unresolved() || p.running() || p.terminal[p.records[4].resultID()].Status != event.StatusFail {
					t.Fatal("older buffered execution was not independently completed")
				}
			})
		}
	}
}

func TestParserLargeDuplicateDeclarationsPublishLive(t *testing.T) {
	const count = 50000
	published := 0
	lastID := ""
	p := newRunParser("/PROJECT", func(e event.Event) {
		if e.Type == event.TypeNodeDiscovered && e.NodeKind == event.KindTest {
			published++
			lastID = e.NodeID
		}
	})
	enterFile(t, p, "/PROJECT/many.test.ts")
	now := time.Unix(100, 0)
	for id := 1; id <= count; id++ {
		message := fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"name":"case","line":2,"url":"/PROJECT/many.test.ts"}}`, id)
		if err := p.handle([]byte(message), now); err != nil {
			t.Fatal(err)
		}
		if published != id || lastID != fmt.Sprintf("bun:many.test.ts::test:case@2#%d", id) {
			t.Fatalf("declaration %d was delayed or merged: published=%d identity=%s", id, published, lastID)
		}
	}
}

func BenchmarkParserDeclarationPublication(b *testing.B) {
	for _, count := range []int{1000, 10000, 50000} {
		messages := make([][]byte, count)
		for i := range messages {
			messages[i] = []byte(fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"name":"case","line":2,"url":"/PROJECT/many.test.ts"}}`, i+1))
		}
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				p := newRunParser("/PROJECT", func(event.Event) {})
				if err := p.beginFile("/PROJECT/many.test.ts"); err != nil {
					b.Fatal(err)
				}
				for _, message := range messages {
					if err := p.handle(message, time.Time{}); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}

func TestParserSourcelessDiagnosticClearsPreviousRunLocation(t *testing.T) {
	s := engine.New()
	// Pass the events through the wire representation, as a remote mirror does.
	emit := func(e event.Event) {
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		var received event.Event
		if err := json.Unmarshal(data, &received); err != nil {
			t.Fatal(err)
		}
		s.Apply(received)
	}
	first := newRunParser("/PROJECT", emit)
	first.diagnosticFailure(event.Failure{Message: "load error", Frames: []event.Frame{{File: "/PROJECT/setup.ts", Line: 2}}})
	if n := s.Get(runtimeID); n.Location == nil || n.Location.Line != 2 {
		t.Fatalf("first diagnostic lost real source: %+v", n)
	}
	second := newRunParser("/PROJECT", emit)
	second.diagnostic("Bun is not available on PATH")
	n := s.Get(runtimeID)
	if n.Location != nil || n.Failure == nil || len(n.Failure.Frames) != 0 || n.Failure.Message != "Bun is not available on PATH" {
		t.Fatalf("source-less retry retained a stale navigation target: %+v", n)
	}
}

func TestRealBunEmptyFocusedRun(t *testing.T) {
	requireBun(t)
	t.Setenv("CI", "false")
	dir := ownershipProject(t)
	writeBunFiles(t, dir, map[string]string{
		"focus.test.ts": `import {describe,test} from "bun:test";
describe.only("empty", () => {});
test("excluded", () => { throw new Error("must not run"); });
`,
	})
	s := engine.New()
	if err := New().Run(runContext(t), dir, adapter.Selection{}, s.Apply); err != nil {
		t.Fatalf("successful zero-test focus became an execution error: %v", err)
	}
	if n := named(t, s, "excluded"); n.Status != event.StatusSkip || n.Failure != nil {
		t.Fatalf("focus-excluded declaration did not finish skipped: %+v", n)
	}
	if n := s.Get(runtimeID); n != nil {
		t.Fatalf("empty focus manufactured runtime error: %+v", n)
	}
}

func TestRealBunSourcelessDiagnosticRetryClearsSource(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	// A teardown diagnostic is flushed by the native observer hooks. A module
	// that throws before any test runs can exit before its inspector error arrives.
	writeBunFiles(t, dir, map[string]string{"diagnostic.test.ts": "import {test,afterAll} from 'bun:test';\nafterAll(()=>{throw new Error('teardown failure');});\ntest('completed',()=>{});\n"})
	a := New()
	s := engine.New()
	if err := a.Run(runContext(t), dir, adapter.Selection{}, s.Apply); err == nil {
		t.Fatal("teardown failure was not returned")
	}
	if n := s.Get(runtimeID); n == nil || n.Location == nil || n.Location.Line != 2 || n.Failure == nil || len(n.Failure.Frames) == 0 {
		t.Fatalf("diagnostic did not establish its real navigation target: %+v", n)
	}
	t.Setenv("PATH", t.TempDir())
	if err := a.Run(runContext(t), dir, adapter.Selection{}, s.Apply); err == nil || !strings.HasPrefix(err.Error(), "bun is not available on PATH;") {
		t.Fatalf("missing executable error = %v", err)
	}
	n := s.Get(runtimeID)
	if n == nil || n.Location != nil || n.Failure == nil || len(n.Failure.Frames) != 0 || !strings.HasPrefix(n.Failure.Message, "bun is not available on PATH;") {
		t.Fatalf("missing executable retained previous source navigation: %+v", n)
	}
	if loc, ok := a.Locate(runtimeID); ok {
		t.Fatalf("adapter retained previous source navigation: %+v", loc)
	}
}

func TestRealBunPrematureZeroExitIsReportingError(t *testing.T) {
	requireBun(t)
	t.Setenv("CI", "false")
	for name, source := range map[string]string{
		"evaluation": `import {test} from "bun:test"; test("must run",()=>{}); process.exit(0);`,
		"beforeAll":  `import {test,beforeAll} from "bun:test"; beforeAll(()=>process.exit(0)); test("must run",()=>{});`,
		"afterAll":   `import {test,describe,afterAll} from "bun:test"; describe.only("empty",()=>{}); test("must run",()=>{}); afterAll(()=>process.exit(0));`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := ownershipProject(t)
			writeBunFiles(t, dir, map[string]string{"exit.test.ts": source})
			s := engine.New()
			if err := New().Run(runContext(t), dir, adapter.Selection{}, s.Apply); err == nil || !strings.Contains(err.Error(), "reading Bun final report") {
				t.Fatalf("premature exit did not report lost results: %v", err)
			}
			if n := s.Get(runtimeID); n == nil || n.Status != event.StatusError || n.Failure == nil {
				t.Fatalf("premature exit lacks visible diagnostic: %+v", n)
			}
			for _, n := range collectNodes(s) {
				if n.Name == "must run" && (n.Status == event.StatusSkip || n.Status == event.StatusPass || n.Status == event.StatusRunning) {
					t.Fatalf("unexecuted test received a fabricated outcome: %+v", n)
				}
			}
		})
	}
}

func TestRealBunConfiguredRepeatsReuseDeclarations(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	writeBunFiles(t, dir, map[string]string{
		"bunfig.toml": "[test]\nrerunEach=3\n",
		"repeat.test.ts": `import {describe,test} from "bun:test";
globalThis.attempt=(globalThis.attempt??0)+1;
describe("repeated",()=>{for(let i=0;i<2;i++)test("same",()=>{if(globalThis.attempt===1)throw new Error("first attempt");});});
`,
	})
	a := New()
	s := engine.New()
	finishes := make(map[string]int)
	emit := func(e event.Event) {
		s.Apply(e)
		if e.Type == event.TypeNodeFinished {
			finishes[e.NodeID]++
		}
	}
	var selected string
	for run := 1; run <= 2; run++ {
		selection := adapter.Selection{}
		if selected != "" {
			selection.NodeIDs = []string{selected}
		}
		if err := a.Run(runContext(t), dir, selection, emit); err != nil {
			t.Fatalf("repeat run %d failed reconciliation: %v", run, err)
		}
		if sum := s.Summary(); sum.Total != 2 || sum.Passed != 2 || sum.Failed != 0 || sum.Errored != 0 {
			t.Fatalf("repeats changed declaration cardinality or latest outcomes: %+v", sum)
		}
		if len(finishes) != 2 {
			t.Fatalf("repeats invented execution identities: %v", finishes)
		}
		for id, count := range finishes {
			if count != 3*run {
				t.Fatalf("repeat completion count for %q = %d, want %d", id, count, 3*run)
			}
			selected = id
		}
		if n := s.Get(runtimeID); n != nil {
			t.Fatalf("ordinary repeated failures became infrastructure error: %+v", n)
		}
	}
}

func TestReconcileEarlierRepeatCannotOverwriteLatestLiveResult(t *testing.T) {
	var rec parserRecorder
	s := engine.New()
	p := newRunParser("/PROJECT", func(e event.Event) { rec.emit(e); s.Apply(e) })
	now := time.Unix(100, 0)
	enterFile(t, p, "/PROJECT/repeat.test.ts")
	feed(t, p, now, `{"method":"TestReporter.found","params":{"id":1,"name":"same","line":2,"url":"/PROJECT/repeat.test.ts"}}`)
	enterFile(t, p, "/PROJECT/repeat.test.ts")
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":2,"name":"same","line":2,"url":"/PROJECT/repeat.test.ts"}}`,
		`{"method":"TestReporter.start","params":{"id":2}}`,
		`{"method":"TestReporter.end","params":{"id":2,"status":"pass"}}`)
	report := `<testsuites><testsuite name="repeat.test.ts" file="repeat.test.ts"><testcase name="same" line="2"><failure message="earlier failure"/></testcase><testcase name="same" line="2"/></testsuite></testsuites>`
	if err := p.reconcile([]byte(report)); err != nil {
		t.Fatal(err)
	}
	if n := named(t, s, "same"); n.Status != event.StatusPass || n.Failure != nil {
		t.Fatalf("earlier missing result overwrote latest completion: %+v", n)
	}
	if sum := s.Summary(); sum.Total != 1 || sum.Passed != 1 || p.running() || p.unresolved() {
		t.Fatalf("repeated recovery lost identity or completion: %+v", sum)
	}
	finished := 0
	for _, e := range rec.events {
		if e.Type == event.TypeNodeFinished {
			finished++
		}
	}
	if finished != 1 {
		t.Fatalf("earlier repeat emitted a stale completion: %d", finished)
	}
	if p.terminal[p.records[1].resultID()].Status != event.StatusFail {
		t.Fatal("earlier repeat was not independently reconciled")
	}
}

func TestParserInterruptedEarlierRepeatPreservesLatestResult(t *testing.T) {
	for _, cleanup := range []event.Status{event.StatusSkip, event.StatusError} {
		for _, latest := range []event.Status{event.StatusPass, event.StatusFail} {
			t.Run(string(cleanup)+"/"+string(latest), func(t *testing.T) {
				s := engine.New()
				var rec parserRecorder
				p := newRunParser("/PROJECT", func(e event.Event) { rec.emit(e); s.Apply(e) })
				now := time.Unix(100, 0)
				enterFile(t, p, "/PROJECT/repeat.test.ts")
				feed(t, p, now,
					`{"method":"TestReporter.found","params":{"id":1,"name":"same","line":2,"url":"/PROJECT/repeat.test.ts"}}`,
					`{"method":"TestReporter.start","params":{"id":1}}`)
				enterFile(t, p, "/PROJECT/repeat.test.ts")
				feed(t, p, now,
					`{"method":"TestReporter.found","params":{"id":2,"name":"same","line":2,"url":"/PROJECT/repeat.test.ts"}}`,
					`{"method":"TestReporter.start","params":{"id":2}}`)
				if latest == event.StatusFail {
					feed(t, p, now, `{"method":"LifecycleReporter.error","params":{"name":"Error","message":"latest failure"}}`)
				}
				feed(t, p, now.Add(125*time.Millisecond), fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":2,"status":%q}}`, latest))
				before := *named(t, s, "same")
				count := len(rec.events)
				p.finish(cleanup, "transport interrupted")
				after := named(t, s, "same")
				if after.Status != latest || after.DurationMs != 125 || !reflect.DeepEqual(after.Failure, before.Failure) || p.running() {
					t.Fatalf("earlier active repeat replaced latest completion: before=%+v after=%+v", before, after)
				}
				for _, e := range rec.events[count:] {
					if e.Type == event.TypeNodeFinished {
						t.Fatalf("earlier active repeat emitted stale cleanup: %+v", e)
					}
				}
			})
		}
	}
}

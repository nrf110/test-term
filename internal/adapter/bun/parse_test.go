package bun

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
)

type parserRecorder struct{ events []event.Event }

func (r *parserRecorder) emit(e event.Event) { r.events = append(r.events, e) }

func (r *parserRecorder) last(t *testing.T, kind event.Type, id string) event.Event {
	t.Helper()
	for i := len(r.events) - 1; i >= 0; i-- {
		if e := r.events[i]; e.Type == kind && e.NodeID == id {
			return e
		}
	}
	t.Fatalf("missing %s for %s", kind, id)
	return event.Event{}
}

func feed(t *testing.T, p *runParser, at time.Time, messages ...string) {
	t.Helper()
	for _, message := range messages {
		if err := p.handle([]byte(message), at); err != nil {
			t.Fatalf("handle %s: %v", message, err)
		}
	}
}

func TestParserRealBunEvents(t *testing.T) {
	data, err := os.ReadFile("testdata/events.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var baseline []event.Event
	for _, renumber := range []bool{false, true} {
		var rec parserRecorder
		p := newRunParser("/PROJECT", rec.emit)
		enterFile(t, p, "/PROJECT/probe.test.ts")
		for index, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if renumber {
				var message map[string]any
				if err := json.Unmarshal([]byte(line), &message); err != nil {
					t.Fatal(err)
				}
				params := message["params"].(map[string]any)
				for _, key := range []string{"id", "parentId"} {
					if value, ok := params[key].(float64); ok {
						params[key] = value + 100
					}
				}
				encoded, err := json.Marshal(message)
				if err != nil {
					t.Fatal(err)
				}
				line = string(encoded)
			}
			feed(t, p, time.Unix(0, int64(index)*int64(time.Millisecond)), line)
		}
		if p.unresolved() || p.running() || !p.failed || p.hadDiagnostic {
			t.Fatalf("unexpected final parser state: %+v", p)
		}
		if renumber {
			if !reflect.DeepEqual(rec.events, baseline) {
				t.Fatalf("renumbering changed stable events\nbaseline: %+v\nreplay: %+v", baseline, rec.events)
			}
			continue
		}
		baseline = rec.events
		file := "bun:probe.test.ts"
		suite := file + "::suite:nested@4#1"
		seen, started := map[string]bool{}, map[string]bool{}
		for _, e := range rec.events {
			switch e.Type {
			case event.TypeNodeDiscovered:
				if e.ParentID != "" && !seen[e.ParentID] {
					t.Fatalf("child precedes parent: %+v", e)
				}
				seen[e.NodeID] = true
			case event.TypeNodeStarted:
				if !seen[e.NodeID] {
					t.Fatalf("start precedes discovery: %+v", e)
				}
				started[e.NodeID] = true
			case event.TypeNodeFinished:
				if e.NodeID == suite || e.NodeID == file {
					t.Fatalf("container finished directly: %+v", e)
				}
				if e.Status != event.StatusSkip && !started[e.NodeID] {
					t.Fatalf("finish precedes start: %+v", e)
				}
			}
		}
		if e := rec.last(t, event.TypeNodeDiscovered, suite); e.ParentID != file || e.NodeKind != event.KindSuite {
			t.Fatalf("suite = %+v", e)
		}
		for id, status := range map[string]event.Status{
			file + "::test:fast+pass@3#1": event.StatusPass,
			file + "::test:gate@9#1":      event.StatusPass,
			suite + "::test:failure@5#1":  event.StatusFail,
			suite + "::test:skipped@6#1":  event.StatusSkip,
			suite + "::test:future@7#1":   event.StatusSkip,
		} {
			if e := rec.last(t, event.TypeNodeFinished, id); e.Status != status {
				t.Errorf("%s status = %s, want %s", id, e.Status, status)
			}
		}
		id := suite + "::test:failure@5#1"
		failure := rec.last(t, event.TypeNodeFinished, id).Failure
		if failure == nil || !strings.Contains(failure.Message, "Expected: 2\nReceived: 1") {
			t.Fatalf("assertion detail = %+v", failure)
		}
		if loc := p.locs[id]; loc.File != "/PROJECT/probe.test.ts" || loc.Line != 5 {
			t.Fatalf("found source lost without frames: %+v", loc)
		}
	}
}

func TestParserLiveDurationAndDuplicateDeclarations(t *testing.T) {
	var rec parserRecorder
	p := newRunParser("/PROJECT", rec.emit)
	enterFile(t, p, "/PROJECT/a space::name.test.ts")
	now := time.Unix(100, 0)
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":1,"name":"case::same","line":8,"url":"file:///PROJECT/a%20space::name.test.ts"}}`,
		`{"method":"TestReporter.found","params":{"id":2,"name":"case::same","line":8,"url":"file:///PROJECT/a%20space::name.test.ts"}}`,
		`{"method":"TestReporter.start","params":{"id":1}}`)
	first := "bun:a space%3A%3Aname.test.ts::test:case%3A%3Asame@8#1"
	second := "bun:a space%3A%3Aname.test.ts::test:case%3A%3Asame@8#2"
	if e := rec.last(t, event.TypeNodeDiscovered, "bun:a space%3A%3Aname.test.ts"); e.Name != "a space::name.test.ts" {
		t.Fatalf("escaped file identity leaked into its display name: %+v", e)
	}
	if e := rec.events[len(rec.events)-1]; e.Type != event.TypeNodeStarted || e.NodeID != first {
		t.Fatalf("not live at start: %+v", e)
	}
	feed(t, p, now.Add(125*time.Millisecond), `{"method":"TestReporter.end","params":{"id":1,"status":"pass","elapsed":99999999999999999}}`)
	if e := rec.events[len(rec.events)-1]; e.NodeID != first || e.Status != event.StatusPass || e.DurationMs != 125 {
		t.Fatalf("not live or incorrect local duration: %+v", e)
	}
	feed(t, p, now, `{"method":"TestReporter.end","params":{"id":2,"status":"timeout","elapsed":99999999999999999}}`)
	if e := rec.last(t, event.TypeNodeFinished, second); e.Status != event.StatusError || e.DurationMs != 0 || e.Failure.Message != "Bun test timed out" {
		t.Fatalf("duplicate case timeout = %+v", e)
	}
	if p.files[first] != "/PROJECT/a space::name.test.ts" || p.files[second] != p.files[first] {
		t.Fatalf("selection file mappings = %v", p.files)
	}
}

func TestParserDurationRoundingAndLabelSkip(t *testing.T) {
	var rec parserRecorder
	p := newRunParser("/PROJECT", rec.emit)
	enterFile(t, p, "/PROJECT/a.test.ts")
	now := time.Unix(100, 0)
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":1,"name":"rounded","line":1,"url":"/PROJECT/a.test.ts"}}`,
		`{"method":"TestReporter.found","params":{"id":2,"name":"label skip","line":2,"url":"/PROJECT/a.test.ts"}}`,
		`{"method":"TestReporter.start","params":{"id":1}}`)
	feed(t, p, now.Add(125500*time.Microsecond),
		`{"method":"TestReporter.end","params":{"id":1,"status":"pass","elapsed":0}}`,
		`{"method":"TestReporter.end","params":{"id":2,"status":"skipped_because_label"}}`)
	if e := rec.last(t, event.TypeNodeFinished, "bun:a.test.ts::test:rounded@1#1"); e.DurationMs != 126 {
		t.Fatalf("duration was not rounded: %+v", e)
	}
	if e := rec.last(t, event.TypeNodeFinished, "bun:a.test.ts::test:label+skip@2#1"); e.Status != event.StatusSkip || e.Failure != nil {
		t.Fatalf("label skip = %+v", e)
	}
}

func TestParserBuffersScriptParentAndTransitions(t *testing.T) {
	var rec parserRecorder
	p := newRunParser("/PROJECT", rec.emit)
	enterFile(t, p, "/PROJECT/buffer.test.ts")
	now := time.Unix(100, 0)
	feed(t, p, now,
		`{"method":"TestReporter.start","params":{"id":3}}`,
		`{"method":"TestReporter.found","params":{"id":3,"parentId":2,"name":"child","line":12,"scriptId":"script"}}`,
		`{"method":"LifecycleReporter.error","params":{"name":"Error","message":"buffered failure"}}`)
	feed(t, p, now.Add(125*time.Millisecond), `{"method":"TestReporter.end","params":{"id":3,"status":"fail"}}`)
	if !p.unresolved() || p.hadDiagnostic || len(rec.events) != 0 {
		t.Fatalf("unresolved events leaked: %+v", rec.events)
	}
	feed(t, p, now.Add(time.Second),
		`{"method":"TestReporter.found","params":{"id":2,"parentId":1,"name":"inner","type":"describe","line":9,"scriptId":"script"}}`,
		`{"method":"TestReporter.found","params":{"id":1,"name":"outer","type":"describe","line":8,"scriptId":"script"}}`,
		`{"method":"Debugger.scriptParsed","params":{"scriptId":"script","url":"/PROJECT/buffer.test.ts"}}`)
	parents := []string{"bun:buffer.test.ts", "bun:buffer.test.ts::suite:outer@8#1", "bun:buffer.test.ts::suite:outer@8#1::suite:inner@9#1"}
	for i, id := range parents {
		if e := rec.events[i]; e.Type != event.TypeNodeDiscovered || e.NodeID != id {
			t.Fatalf("parent-first event %d = %+v", i, e)
		}
	}
	id := parents[2] + "::test:child@12#1"
	if e := rec.last(t, event.TypeNodeFinished, id); e.Status != event.StatusFail || e.DurationMs != 125 || !strings.Contains(e.Failure.Message, "buffered failure") {
		t.Fatalf("buffered result = %+v", e)
	}
	if p.unresolved() || p.running() {
		t.Fatal("resolved declarations remained unresolved/running")
	}
}

func TestParserEmptyDescribesDoNotBecomeRunnableLeaves(t *testing.T) {
	var rec parserRecorder
	session := engine.New()
	p := newRunParser("/PROJECT", func(e event.Event) {
		rec.emit(e)
		session.Apply(e)
	})
	enterFile(t, p, "/PROJECT/empty.test.ts")
	now := time.Unix(100, 0)
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":1,"name":"group","type":"describe","line":2}}`,
		`{"method":"TestReporter.found","params":{"id":2,"parentId":1,"type":"describe"}}`,
		`{"method":"TestReporter.start","params":{"id":1}}`,
		`{"method":"TestReporter.end","params":{"id":1,"status":"pass"}}`)
	if len(rec.events) != 0 || p.unresolved() || p.running() {
		t.Fatalf("empty describes became runnable or unresolved: %+v", rec.events)
	}
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":3,"name":"ok","line":4}}`,
		`{"method":"TestReporter.start","params":{"id":3}}`,
		`{"method":"TestReporter.end","params":{"id":3,"status":"pass"}}`)
	if summary := session.Summary(); summary.Total != 1 || summary.Passed != 1 {
		t.Fatalf("empty describes inflated native one-test result: %+v", summary)
	}
	emptyID := "bun:empty.test.ts::suite:group@2#1"
	if session.Get(emptyID) != nil || p.records[1].stableID != emptyID {
		t.Fatal("empty describe must retain its identity without a runnable node")
	}

	// A hidden declaration still occupies its occurrence in declaration order.
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":4,"name":"group","type":"describe","line":2}}`,
		`{"method":"TestReporter.start","params":{"id":5}}`,
		`{"method":"TestReporter.found","params":{"id":5,"parentId":4,"name":"live"}}`)
	liveID := "bun:empty.test.ts::suite:group@2#2::test:live@0#1"
	if node := session.Get(liveID); node == nil || node.Status != event.StatusRunning {
		t.Fatalf("late suite publication lost its live descendant: %+v", node)
	}
	feed(t, p, now.Add(125*time.Millisecond),
		`{"method":"TestReporter.end","params":{"id":5,"status":"pass"}}`,
		`{"method":"TestReporter.start","params":{"id":6}}`,
		`{"method":"TestReporter.end","params":{"id":6,"status":"pass"}}`,
		`{"method":"TestReporter.found","params":{"id":6,"parentId":2,"name":""}}`)
	innerID := emptyID + "::suite:@0#1"
	childID := innerID + "::test:@0#1"
	if node := session.Get(childID); node == nil || node.Status != event.StatusPass || node.ParentID != innerID {
		t.Fatalf("buffered descendant lost previously hidden hierarchy: %+v", node)
	}
	seen := make(map[string]bool)
	for _, e := range rec.events {
		if e.Type != event.TypeNodeDiscovered {
			continue
		}
		if e.ParentID != "" && !seen[e.ParentID] {
			t.Fatalf("published child before its previously hidden parent: %+v", e)
		}
		seen[e.NodeID] = true
	}
	if summary := session.Summary(); summary.Total != 3 || summary.Passed != 3 {
		t.Fatalf("published structure changed the number of real test cases: %+v", summary)
	}
}

func TestParserOptionalNativeDeclarationMetadata(t *testing.T) {
	var rec parserRecorder
	p := newRunParser("/PROJECT", rec.emit)
	enterFile(t, p, "/PROJECT/main.test.ts")
	now := time.Unix(100, 0)
	feed(t, p, now,
		`{"method":"TestReporter.start","params":{"id":3}}`,
		`{"method":"TestReporter.found","params":{"id":3,"parentId":2,"name":"unknown","type":"test","line":0}}`)
	feed(t, p, now.Add(125*time.Millisecond),
		`{"method":"TestReporter.end","params":{"id":3,"status":"pass"}}`,
		`{"method":"TestReporter.found","params":{"id":2,"parentId":1,"name":"concise","type":"describe"}}`)
	if len(rec.events) != 0 {
		t.Fatalf("source-less child escaped its unresolved parent: %+v", rec.events)
	}
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":1,"type":"describe","url":"/PROJECT/helper.ts","line":5}}`,
		`{"method":"TestReporter.found","params":{"id":4,"type":"test"}}`,
		`{"method":"TestReporter.found","params":{"id":5,"name":"","type":"test"}}`,
		`{"method":"TestReporter.start","params":{"id":4}}`,
		`{"method":"TestReporter.end","params":{"id":4,"status":"pass"}}`,
		`{"method":"TestReporter.end","params":{"id":5,"status":"skip"}}`)
	outer := "bun:main.test.ts::suite:@5#1"
	inner := outer + "::suite:concise@0#1"
	child := inner + "::test:unknown@0#1"
	for index, id := range []string{"bun:main.test.ts", outer, inner, child} {
		if e := rec.events[index]; e.Type != event.TypeNodeDiscovered || e.NodeID != id {
			t.Fatalf("optional metadata changed parent-first identity: %+v", rec.events)
		}
	}
	if e := rec.last(t, event.TypeNodeDiscovered, outer); e.Name != "" || e.Location == nil || e.Location.File != "/PROJECT/helper.ts" || e.Location.Line != 5 {
		t.Fatalf("unnamed suite lost known source: %+v", e)
	}
	for _, id := range []string{inner, child, "bun:main.test.ts::test:@0#1", "bun:main.test.ts::test:@0#2"} {
		if e := rec.last(t, event.TypeNodeDiscovered, id); e.Location != nil {
			t.Fatalf("invented a declaration location for %s: %+v", id, e.Location)
		}
		if loc, ok := p.locs[id]; ok {
			t.Fatalf("invented a source lookup for %s: %+v", id, loc)
		}
		if p.files[id] != "/PROJECT/main.test.ts" {
			t.Fatalf("optional source lost owning file: %s -> %q", id, p.files[id])
		}
	}
	if e := rec.last(t, event.TypeNodeFinished, child); e.Status != event.StatusPass || e.DurationMs != 125 {
		t.Fatalf("buffered source-less test lost its live outcome: %+v", e)
	}
	if e := rec.last(t, event.TypeNodeFinished, "bun:main.test.ts::test:@0#1"); e.Status != event.StatusPass {
		t.Fatalf("omitted name did not finish independently: %+v", e)
	}
	if e := rec.last(t, event.TypeNodeFinished, "bun:main.test.ts::test:@0#2"); e.Status != event.StatusSkip {
		t.Fatalf("explicit empty name merged with omitted name: %+v", e)
	}
	if p.unresolved() || p.running() || p.hadDiagnostic || p.failed {
		t.Fatalf("valid optional metadata became an execution error: %+v", p)
	}
}

func TestParserVirtualSourcesAndDelayedUnknownScript(t *testing.T) {
	var rec parserRecorder
	p := newRunParser("/PROJECT", rec.emit)
	enterFile(t, p, "/PROJECT/main.test.ts")
	now := time.Unix(100, 0)
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":1,"name":"inline","line":3,"url":"https://example.invalid/virtual.ts"}}`,
		`{"method":"TestReporter.end","params":{"id":1,"status":"pass"}}`,
		`{"method":"TestReporter.found","params":{"id":2,"name":"delayed","line":3,"scriptId":"virtual"}}`,
		`{"method":"TestReporter.end","params":{"id":2,"status":"pass"}}`)
	if !p.unresolved() {
		t.Fatal("unobserved script mapping did not remain pending")
	}
	feed(t, p, now,
		`{"method":"Debugger.scriptParsed","params":{"scriptId":"virtual","url":"https://example.invalid/virtual.ts"}}`,
		`{"method":"Debugger.scriptParsed","params":{"scriptId":"empty","url":""}}`,
		`{"method":"TestReporter.found","params":{"id":3,"name":"known unknown","line":3,"scriptId":"empty"}}`,
		`{"method":"TestReporter.end","params":{"id":3,"status":"pass"}}`)
	for _, name := range []string{"inline", "delayed", "known unknown"} {
		id := childIdentity("bun:main.test.ts", string(event.KindTest), name, 3, 1)
		if e := rec.last(t, event.TypeNodeDiscovered, id); e.Location != nil {
			t.Fatalf("virtual source fabricated a local declaration: %+v", e)
		}
		if loc, ok := p.locs[id]; ok {
			t.Fatalf("virtual source fabricated a source lookup: %+v", loc)
		}
		if p.files[id] != "/PROJECT/main.test.ts" {
			t.Fatalf("virtual source lost its runnable entrypoint: %s -> %q", id, p.files[id])
		}
		if e := rec.last(t, event.TypeNodeFinished, id); e.Status != event.StatusPass {
			t.Fatalf("virtual source lost its result: %+v", e)
		}
	}
	if p.unresolved() || p.running() {
		t.Fatal("known virtual or unknown source remained pending")
	}
}

func TestParserDuplicateOrderWithDelayedScript(t *testing.T) {
	var rec parserRecorder
	p := newRunParser("/PROJECT", rec.emit)
	enterFile(t, p, "/PROJECT/dup.test.ts")
	feed(t, p, time.Now(),
		`{"method":"TestReporter.found","params":{"id":8,"name":"same","line":2,"scriptId":"late"}}`,
		`{"method":"TestReporter.found","params":{"id":3,"name":"same","line":2,"url":"/PROJECT/dup.test.ts"}}`,
		`{"method":"TestReporter.end","params":{"id":3,"status":"pass"}}`,
		`{"method":"TestReporter.end","params":{"id":8,"status":"fail"}}`,
		`{"method":"Debugger.scriptParsed","params":{"scriptId":"late","url":"/PROJECT/dup.test.ts"}}`)
	for id, status := range map[string]event.Status{"bun:dup.test.ts::test:same@2#1": event.StatusFail, "bun:dup.test.ts::test:same@2#2": event.StatusPass} {
		if e := rec.last(t, event.TypeNodeFinished, id); e.Status != status {
			t.Fatalf("declaration identity swapped: %+v", e)
		}
	}
}

func TestParserErrorFramesAndExpectedFailure(t *testing.T) {
	var rec parserRecorder
	p := newRunParser("/PROJECT", rec.emit)
	enterFile(t, p, "/PROJECT/found.test.ts")
	now := time.Now()
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":1,"name":"expected failure","line":4,"url":"/PROJECT/found.test.ts","scriptId":"other"}}`,
		`{"method":"Debugger.scriptParsed","params":{"scriptId":"other","url":"/PROJECT/wrong.test.ts"}}`,
		`{"method":"TestReporter.start","params":{"id":1}}`,
		`{"method":"LifecycleReporter.error","params":{"name":"AssertionError","message":"expected assertion","urls":["bun:internal","/PROJECT/node_modules/pkg/a.js","file:///PROJECT/source%20file.ts"],"lineColumns":[1,2,3,4,17,9],"sourceLines":["","expect(value).toBe(2)"]}}`,
		`{"method":"TestReporter.end","params":{"id":1,"status":"pass"}}`)
	id := "bun:found.test.ts::test:expected+failure@4#1"
	if e := rec.last(t, event.TypeNodeFinished, id); e.Failure != nil || e.Status != event.StatusPass || p.failed {
		t.Fatalf("expected failure leaked: %+v", e)
	}
	if p.locs[id].Line != 4 {
		t.Fatal("expected failure changed source location")
	}
	feed(t, p, now,
		`{"method":"TestReporter.start","params":{"id":1}}`,
		`{"method":"LifecycleReporter.error","params":{"name":"AssertionError","message":"actual assertion","urls":["bun:internal","/PROJECT/node_modules/pkg/a.js","file:///PROJECT/source%20file.ts"],"lineColumns":[1,2,3,4,17,9],"sourceLines":["","expect(value).toBe(2)"]}}`,
		`{"method":"TestReporter.end","params":{"id":1,"status":"fail"}}`)
	failure := rec.last(t, event.TypeNodeFinished, id).Failure
	if failure == nil || !strings.Contains(failure.Message, "AssertionError: actual assertion") || !strings.Contains(failure.Message, "expect(value).toBe(2)") || strings.Contains(failure.Message, "expected assertion") {
		t.Fatalf("failure detail = %+v", failure)
	}
	want := []event.Frame{{File: "/PROJECT/source file.ts", Line: 17, Col: 9}}
	if !reflect.DeepEqual(failure.Frames, want) {
		t.Fatalf("frames = %+v, want %+v", failure.Frames, want)
	}
	if p.locs[id] != (event.Location{File: "/PROJECT/source file.ts", Line: 17, Col: 9}) {
		t.Fatalf("jump location = %+v", p.locs[id])
	}
}

func TestParserSourcePreviewInSourceOrder(t *testing.T) {
	var rec parserRecorder
	p := newRunParser("/PROJECT", rec.emit)
	enterFile(t, p, "/PROJECT/preview.test.ts")
	feed(t, p, time.Now(),
		`{"method":"TestReporter.found","params":{"id":1,"name":"preview","line":1,"url":"/PROJECT/preview.test.ts"}}`,
		`{"method":"TestReporter.start","params":{"id":1}}`,
		`{"method":"LifecycleReporter.error","params":{"name":"Error","message":"preview failure","sourceLines":[" throw Error('preview failure');"," const value = 1;","test('preview',()=>{"]}}`,
		`{"method":"TestReporter.end","params":{"id":1,"status":"fail"}}`)
	failure := rec.last(t, event.TypeNodeFinished, "bun:preview.test.ts::test:preview@1#1").Failure
	if failure == nil {
		t.Fatal("missing failure preview")
	}
	previous := -1
	for _, line := range []string{"test('preview',()=>{", " const value = 1;", " throw Error('preview failure');"} {
		position := strings.Index(failure.Message, line)
		if position <= previous {
			t.Fatalf("source preview is missing or reversed at %q: %s", line, failure.Message)
		}
		previous = position
	}
}

func TestParserEmptyNativeErrors(t *testing.T) {
	for _, source := range []string{`["throw \"\""]`, `[]`} {
		t.Run(source, func(t *testing.T) {
			var rec parserRecorder
			p := newRunParser("/PROJECT", rec.emit)
			enterFile(t, p, "/PROJECT/empty.test.ts")
			now := time.Now()
			feed(t, p, now,
				`{"method":"TestReporter.found","params":{"id":1,"name":"empty exception","url":"/PROJECT/empty.test.ts","line":2}}`,
				`{"method":"TestReporter.start","params":{"id":1}}`,
				`{"method":"LifecycleReporter.error","params":{"name":"","message":"","urls":["/PROJECT/empty.test.ts"],"lineColumns":[7,9],"sourceLines":`+source+`}}`,
				`{"method":"TestReporter.end","params":{"id":1,"status":"fail"}}`)
			id := "bun:empty.test.ts::test:empty+exception@2#1"
			e := rec.last(t, event.TypeNodeFinished, id)
			wantFrames := []event.Frame{{File: "/PROJECT/empty.test.ts", Line: 7, Col: 9}}
			if e.Status != event.StatusFail || e.Failure == nil || !reflect.DeepEqual(e.Failure.Frames, wantFrames) || p.hadDiagnostic {
				t.Fatalf("empty exception lost its ordinary failure/source: %+v", e)
			}
			if source != `[]` && !strings.Contains(e.Failure.Message, `throw ""`) {
				t.Fatalf("empty exception lost source preview: %+v", e.Failure)
			}
			if source == `[]` && e.Failure.Message != "Bun test failed" {
				t.Fatalf("empty exception suppressed ordinary failure fallback: %+v", e.Failure)
			}
			feed(t, p, now,
				`{"method":"TestReporter.start","params":{"id":1}}`,
				`{"method":"LifecycleReporter.error","params":{"name":"","message":""}}`,
				`{"method":"TestReporter.end","params":{"id":1,"status":"pass"}}`)
			if e := rec.last(t, event.TypeNodeFinished, id); e.Status != event.StatusPass || e.Failure != nil || p.hadDiagnostic {
				t.Fatalf("expected empty exception became a reporting failure: %+v", e)
			}
		})
	}
	var rec parserRecorder
	p := newRunParser("/PROJECT", rec.emit)
	feed(t, p, time.Now(), `{"method":"LifecycleReporter.error","params":{"name":"","message":""}}`)
	if e := rec.last(t, event.TypeNodeFinished, runtimeID); e.Status != event.StatusError || !p.hadDiagnostic {
		t.Fatalf("empty exception outside a test was dropped: %+v", e)
	}
}

func TestParserConcurrentFramesDoNotChooseAnotherTestsSource(t *testing.T) {
	var rec parserRecorder
	p := newRunParser("/PROJECT", rec.emit)
	enterFile(t, p, "/PROJECT/concurrent.test.ts")
	feed(t, p, time.Now(),
		`{"method":"TestReporter.found","params":{"id":1,"name":"one","line":2,"url":"/PROJECT/concurrent.test.ts"}}`,
		`{"method":"TestReporter.found","params":{"id":2,"name":"two","line":6,"url":"/PROJECT/concurrent.test.ts"}}`,
		`{"method":"TestReporter.start","params":{"id":1}}`,
		`{"method":"TestReporter.start","params":{"id":2}}`,
		`{"method":"LifecycleReporter.error","params":{"message":"one failed","urls":["/PROJECT/concurrent.test.ts"],"lineColumns":[4,8]}}`,
		`{"method":"TestReporter.end","params":{"id":1,"status":"fail"}}`,
		`{"method":"LifecycleReporter.error","params":{"message":"two failed","urls":["/PROJECT/concurrent.test.ts"],"lineColumns":[8,8]}}`,
		`{"method":"TestReporter.end","params":{"id":2,"status":"fail"}}`)
	one := "bun:concurrent.test.ts::test:one@2#1"
	two := "bun:concurrent.test.ts::test:two@6#1"
	if loc := p.locs[one]; loc.Line != 2 {
		t.Fatalf("shared context replaced declaration location: %+v", loc)
	}
	if loc := p.locs[two]; loc.Line != 8 || loc.Col != 8 {
		t.Fatalf("shared context overrode uniquely attributed assertion: %+v", loc)
	}
	if failure := rec.last(t, event.TypeNodeFinished, one).Failure; failure == nil || len(failure.Frames) != 0 {
		t.Fatalf("shared frames became authoritative editor targets: %+v", failure)
	}
	failure := rec.last(t, event.TypeNodeFinished, two).Failure
	want := []event.Frame{{File: "/PROJECT/concurrent.test.ts", Line: 8, Col: 8}}
	if failure == nil || !reflect.DeepEqual(failure.Frames, want) || !strings.Contains(failure.Message, "Concurrent Bun error context") || !strings.Contains(failure.Message, "/PROJECT/concurrent.test.ts:4:8") || !strings.Contains(failure.Message, "two failed") {
		t.Fatalf("source attribution lost labeled shared context: %+v", failure)
	}
}

func TestParserConcurrentErrorContextAndRetryReset(t *testing.T) {
	var rec parserRecorder
	p := newRunParser("/PROJECT", rec.emit)
	enterFile(t, p, "/PROJECT/a.test.ts")
	now := time.Now()
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":1,"name":"one","line":1,"url":"/PROJECT/a.test.ts"}}`,
		`{"method":"TestReporter.found","params":{"id":2,"name":"two","line":2,"url":"/PROJECT/a.test.ts"}}`,
		`{"method":"TestReporter.start","params":{"id":1}}`,
		`{"method":"TestReporter.start","params":{"id":2}}`,
		`{"method":"LifecycleReporter.error","params":{"message":"ambiguous assertion"}}`,
		`{"method":"TestReporter.end","params":{"id":1,"status":"fail"}}`,
		`{"method":"TestReporter.end","params":{"id":2,"status":"pass"}}`)
	one, two := "bun:a.test.ts::test:one@1#1", "bun:a.test.ts::test:two@2#1"
	failure := rec.last(t, event.TypeNodeFinished, one).Failure
	if failure == nil || !strings.HasPrefix(failure.Message, "Concurrent Bun error context (the inspector does not identify the owning test):\n") || !strings.Contains(failure.Message, "ambiguous assertion") {
		t.Fatalf("ambiguous failure attribution = %+v", failure)
	}
	if rec.last(t, event.TypeNodeFinished, two).Failure != nil {
		t.Fatal("concurrent context attached to passing test")
	}
	feed(t, p, now, `{"method":"TestReporter.start","params":{"id":1}}`, `{"method":"TestReporter.end","params":{"id":1,"status":"fail"}}`)
	if e := rec.last(t, event.TypeNodeFinished, one); e.Failure.Message != "Bun test failed" {
		t.Fatalf("retry retained old error: %+v", e)
	}
	var discovered, finishes int
	for _, e := range rec.events {
		if e.NodeID == one {
			if e.Type == event.TypeNodeDiscovered {
				discovered++
			}
			if e.Type == event.TypeNodeFinished {
				finishes++
			}
		}
	}
	if discovered != 1 || finishes != 2 {
		t.Fatalf("retry created new identity: discoveries=%d finishes=%d", discovered, finishes)
	}
}

func TestParserRetryRestoresDeclarationLocation(t *testing.T) {
	for _, source := range []string{"/PROJECT/a.test.ts", ""} {
		for _, concurrent := range []bool{false, true} {
			name := "unknown-source"
			if source != "" {
				name = "known-source"
			}
			if concurrent {
				name += "/concurrent-error"
			} else {
				name += "/timeout"
			}
			t.Run(name, func(t *testing.T) {
				var rec parserRecorder
				p := newRunParser("/PROJECT", rec.emit)
				enterFile(t, p, "/PROJECT/a.test.ts")
				found, err := json.Marshal(foundRecord{ID: 1, URL: source, Line: 4, Name: "retry"})
				if err != nil {
					t.Fatal(err)
				}
				now := time.Unix(0, 0)
				feed(t, p, now,
					`{"method":"TestReporter.found","params":`+string(found)+`}`,
					`{"method":"TestReporter.start","params":{"id":1}}`,
					`{"method":"LifecycleReporter.error","params":{"message":"first attempt","urls":["/PROJECT/assertions.ts"],"lineColumns":[17,9]}}`,
					`{"method":"TestReporter.end","params":{"id":1,"status":"fail"}}`)
				id := "bun:a.test.ts::test:retry@4#1"
				if loc := p.locs[id]; loc != (event.Location{File: "/PROJECT/assertions.ts", Line: 17, Col: 9}) {
					t.Fatalf("first attempt lost its assertion location: %+v", loc)
				}
				feed(t, p, now, `{"method":"TestReporter.start","params":{"id":1}}`)
				checkLocation := func() {
					t.Helper()
					loc, ok := p.locs[id]
					want := event.Location{File: source, Line: 4}
					if source == "" {
						if ok {
							t.Fatalf("source-less retry retained a jump target: %+v", loc)
						}
					} else if !ok || loc != want {
						t.Fatalf("retry location = %+v, present %v; want %+v", loc, ok, want)
					}
				}
				checkLocation()
				status := "timeout"
				if concurrent {
					status = "fail"
					feed(t, p, now,
						`{"method":"TestReporter.found","params":{"id":2,"url":"/PROJECT/a.test.ts","line":8,"name":"other"}}`,
						`{"method":"TestReporter.start","params":{"id":2}}`,
						`{"method":"LifecycleReporter.error","params":{"message":"shared error","urls":["/PROJECT/assertions.ts"],"lineColumns":[27,3]}}`,
						`{"method":"TestReporter.end","params":{"id":2,"status":"pass"}}`)
				}
				feed(t, p, now, `{"method":"TestReporter.end","params":{"id":1,"status":"`+status+`"}}`)
				checkLocation()
				failure := rec.last(t, event.TypeNodeFinished, id).Failure
				if failure == nil || len(failure.Frames) != 0 || strings.Contains(failure.Message, "first attempt") {
					t.Fatalf("retry retained authoritative failure detail: %+v", failure)
				}
				if concurrent {
					if !strings.HasPrefix(failure.Message, "Concurrent Bun error context") {
						t.Fatalf("concurrent retry lost labeled context: %+v", failure)
					}
				} else if failure.Message != "Bun test timed out" {
					t.Fatalf("frameless retry failure = %+v", failure)
				}
			})
		}
	}
}

func TestParserDiagnosticsAndFinish(t *testing.T) {
	for _, status := range []event.Status{event.StatusSkip, event.StatusError} {
		t.Run(string(status), func(t *testing.T) {
			var rec parserRecorder
			p := newRunParser("/PROJECT", rec.emit)
			enterFile(t, p, "/PROJECT/a.test.ts")
			feed(t, p, time.Now(),
				`{"method":"TestReporter.found","params":{"id":1,"name":"done","url":"/PROJECT/a.test.ts"}}`,
				`{"method":"TestReporter.found","params":{"id":2,"name":"running","url":"/PROJECT/a.test.ts"}}`,
				`{"method":"TestReporter.found","params":{"id":3,"name":"suite","type":"describe","url":"/PROJECT/a.test.ts"}}`,
				`{"method":"TestReporter.start","params":{"id":3}}`,
				`{"method":"TestReporter.end","params":{"id":3,"status":"pass"}}`,
				`{"method":"TestReporter.end","params":{"id":1,"status":"pass"}}`,
				`{"method":"TestReporter.start","params":{"id":2}}`)
			p.finish(status, "reporting lost")
			if p.running() || p.hadDiagnostic {
				t.Fatal("finish left running tests or invented diagnostic")
			}
			if e := rec.last(t, event.TypeNodeFinished, "bun:a.test.ts::test:done@0#1"); e.Status != event.StatusPass {
				t.Fatal("completed result changed")
			}
			e := rec.last(t, event.TypeNodeFinished, "bun:a.test.ts::test:running@0#1")
			if e.Status != status || (status == event.StatusSkip && e.Failure != nil) || (status == event.StatusError && (e.Failure == nil || e.Failure.Message != "reporting lost")) {
				t.Fatalf("unfinished result = %+v", e)
			}
			for _, e := range rec.events {
				if e.NodeID == "bun:a.test.ts::suite:suite@0#1" {
					t.Fatalf("empty suite became a runnable leaf: %+v", e)
				}
			}
		})
	}
	var rec parserRecorder
	p := newRunParser("/PROJECT", rec.emit)
	feed(t, p, time.Now(), `{"method":"LifecycleReporter.error","params":{"name":"Error","message":"load failed"}}`)
	p.diagnostic("transport closed")
	if !p.hadDiagnostic || !p.failed || rec.events[0].NodeID != runtimeID || rec.events[0].Type != event.TypeNodeDiscovered {
		t.Fatalf("runtime diagnostic not visible: %+v", rec.events)
	}
	if e := rec.last(t, event.TypeNodeFinished, runtimeID); e.Status != event.StatusError || e.Failure.Message != "Error: load failed\n\ntransport closed" {
		t.Fatalf("diagnostics overwritten: %+v", e)
	}
	if len(rec.events) != 3 {
		t.Fatalf("runtime diagnostic discovered repeatedly: %+v", rec.events)
	}
}

func TestParserRuntimeDiagnosticsPreserveSourceAcrossAppends(t *testing.T) {
	for _, priorInfrastructure := range []bool{false, true} {
		name := "native error first"
		if priorInfrastructure {
			name = "message-only diagnostic first"
		}
		t.Run(name, func(t *testing.T) {
			var rec parserRecorder
			session := engine.New()
			p := newRunParser("/PROJECT", func(e event.Event) {
				rec.emit(e)
				session.Apply(e)
			})
			if priorInfrastructure {
				p.diagnostic("initial protocol problem")
			}
			now := time.Unix(100, 0)
			feed(t, p, now,
				`{"method":"LifecycleReporter.error","params":{"name":"Error","message":"module throw","urls":["/PROJECT/module.ts",""],"lineColumns":[2,7,2,1]}}`,
				`{"method":"LifecycleReporter.error","params":{"name":"Error","message":"second module throw","urls":["bun:internal","/PROJECT/node_modules/pkg/index.js","file:///PROJECT/another%20module.ts"],"lineColumns":[1,1,3,4,8,9]}}`)
			p.diagnostic("inspector transport closed")
			node := session.Get(runtimeID)
			wantFrames := []event.Frame{
				{File: "/PROJECT/module.ts", Line: 2, Col: 7},
				{File: "/PROJECT/another module.ts", Line: 8, Col: 9},
			}
			if node == nil || node.Status != event.StatusError || node.Failure == nil || !reflect.DeepEqual(node.Failure.Frames, wantFrames) {
				t.Fatalf("runtime diagnostic lost accumulated native frames: %+v", node)
			}
			wantLocation := event.Location{File: "/PROJECT/module.ts", Line: 2, Col: 7}
			if node.Location == nil || *node.Location != wantLocation || p.locs[runtimeID] != wantLocation {
				t.Fatalf("runtime diagnostic lost first editor/Locate target: node=%+v cache=%+v", node.Location, p.locs[runtimeID])
			}
			wantMessage := "Error: module throw\n\nError: second module throw\n\ninspector transport closed"
			if priorInfrastructure {
				wantMessage = "initial protocol problem\n\n" + wantMessage
			}
			if node.Failure.Message != wantMessage {
				t.Fatalf("runtime diagnostic overwrote earlier detail: %q", node.Failure.Message)
			}
			firstNative := rec.events[1]
			if priorInfrastructure {
				firstNative = rec.events[3]
			}
			if firstNative.Type != event.TypeNodeFinished || len(firstNative.Failure.Frames) != 1 || firstNative.Failure.Frames[0] != wantFrames[0] {
				t.Fatalf("later diagnostic mutated a previously emitted native result: %+v", firstNative)
			}
		})
	}
}

func TestParserProtocolErrorsAndUnrelatedMessages(t *testing.T) {
	for _, message := range []string{
		`{"error":{"code":-1,"message":"unsupported"},"id":1}`,
		`{"method":"TestReporter.found","params":{"id":1,"name":"a","type":"mystery","url":"/PROJECT/a.test.ts"}}`,
		`{"method":"TestReporter.found","params":{"id":1,"name":"a","parentId":1,"url":"/PROJECT/a.test.ts"}}`,
		`{"method":"TestReporter.start","params":{"id":"not numeric"}}`,
		`{"method":"TestReporter.start","params":{}}`,
		`{"method":"TestReporter.end","params":{"id":1,"status":"mystery"}}`,
		`{"method":"LifecycleReporter.error","params":{"message":"error","urls":["/PROJECT/a.ts"],"lineColumns":[1]}}`,
		`{"method":"LifecycleReporter.error","params":{}}`,
		`{"method":"LifecycleReporter.error","params":{"message":"error","urls":["/PROJECT/a.ts"],"lineColumns":[-1,1]}}`,
		`{"method":"Debugger.scriptParsed","params":{"url":"/PROJECT/a.ts"}}`,
		`{"method":"TestReporter.start","params":null}`,
		`{"method":"TestReporter.end","params":[]}`,
		`{`,
	} {
		t.Run(message, func(t *testing.T) {
			var rec parserRecorder
			p := newRunParser("/PROJECT", rec.emit)
			enterFile(t, p, "/PROJECT/a.test.ts")
			if err := p.handle([]byte(message), time.Now()); err == nil {
				t.Fatalf("malformed recognized message accepted: %s", message)
			}
		})
	}
	var rec parserRecorder
	p := newRunParser("/PROJECT", rec.emit)
	enterFile(t, p, "/PROJECT/a.test.ts")
	feed(t, p, time.Now(), `{"id":1,"result":{}}`, `{"method":"Runtime.consoleAPICalled","params":["unrelated"]}`,
		`{"method":"TestReporter.found","params":{"id":1,"name":"unresolved","scriptId":"missing"}}`)
	if !p.unresolved() || len(rec.events) != 0 {
		t.Fatal("unresolved record lost or unrelated message emitted events")
	}
}

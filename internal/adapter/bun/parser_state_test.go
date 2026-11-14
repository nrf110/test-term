package bun

import (
	"encoding/json"
	"fmt"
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
	writeBunFiles(t, dir, map[string]string{"load.test.ts": "import 'bun:test';\nthrow new Error('load failure');\n"})
	a := New()
	s := engine.New()
	if err := a.Run(runContext(t), dir, adapter.Selection{}, s.Apply); err == nil {
		t.Fatal("load failure was not returned")
	}
	if n := s.Get(runtimeID); n == nil || n.Location == nil || n.Location.Line != 2 || n.Failure == nil || len(n.Failure.Frames) == 0 {
		t.Fatalf("load failure did not establish its real navigation target: %+v", n)
	}
	t.Setenv("PATH", t.TempDir())
	if err := a.Run(runContext(t), dir, adapter.Selection{}, s.Apply); err == nil || !strings.HasPrefix(err.Error(), "Bun is not available on PATH;") {
		t.Fatalf("missing executable error = %v", err)
	}
	n := s.Get(runtimeID)
	if n == nil || n.Location != nil || n.Failure == nil || len(n.Failure.Frames) != 0 || !strings.HasPrefix(n.Failure.Message, "Bun is not available on PATH;") {
		t.Fatalf("missing executable retained previous source navigation: %+v", n)
	}
	if loc, ok := a.Locate(runtimeID); ok {
		t.Fatalf("adapter retained previous source navigation: %+v", loc)
	}
}

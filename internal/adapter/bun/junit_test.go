package bun

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
)

func TestReconcileLostInspectorTail(t *testing.T) {
	data, err := os.ReadFile("testdata/results.xml")
	if err != nil {
		t.Fatal(err)
	}
	var rec parserRecorder
	s := engine.New()
	p := newRunParser("/PROJECT", func(e event.Event) { rec.emit(e); s.Apply(e) })
	enterFile(t, p, "/PROJECT/math.test.ts")
	now := time.Unix(100, 0)
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":1,"name":"arithmetic","type":"describe","url":"/PROJECT/math.test.ts","line":3}}`,
		`{"method":"TestReporter.found","params":{"id":2,"parentId":1,"name":"adds","url":"/PROJECT/math.test.ts","line":4}}`,
		`{"method":"TestReporter.found","params":{"id":3,"parentId":1,"name":"fails intentionally","url":"/PROJECT/math.test.ts","line":5}}`,
		`{"method":"TestReporter.start","params":{"id":2}}`)
	feed(t, p, now.Add(125*time.Millisecond),
		`{"method":"TestReporter.end","params":{"id":2,"status":"pass"}}`,
		`{"method":"TestReporter.start","params":{"id":3}}`,
		`{"method":"LifecycleReporter.error","params":{"message":"actual live assertion detail","urls":["/PROJECT/math.test.ts"],"lineColumns":[5,20]}}`)
	if err := p.reconcile(data); err != nil {
		t.Fatal(err)
	}
	suite := "bun:math.test.ts::suite:arithmetic@3#1"
	pass := rec.last(t, event.TypeNodeFinished, suite+"::test:adds@4#1")
	if pass.DurationMs != 125 || pass.Status != event.StatusPass {
		t.Fatalf("live result replaced: %+v", pass)
	}
	failure := rec.last(t, event.TypeNodeFinished, suite+"::test:fails+intentionally@5#1")
	if failure.Status != event.StatusFail || failure.Failure == nil || failure.Failure.Message != "actual live assertion detail" || len(failure.Failure.Frames) != 1 || failure.Failure.Frames[0].Line != 5 {
		t.Fatalf("lost active failure detail: %+v", failure)
	}
	for suffix, status := range map[string]event.Status{"#1": event.StatusPass, "#2": event.StatusFail} {
		n := s.Get(suite + "::test:same+label@11" + suffix)
		if n == nil || n.Status != status {
			t.Fatalf("duplicate %s has wrong final result: %+v", suffix, n)
		}
	}
	nested := s.Get(suite + "::suite:nested@8#1::test:still+adds@9#1")
	if nested == nil || nested.Status != event.StatusPass || nested.Location.Line != 9 {
		t.Fatalf("lost nested declaration: %+v", nested)
	}
	if p.running() || p.unresolved() || p.hadDiagnostic {
		t.Fatalf("report did not close truncated run: running=%v unresolved=%v diagnostic=%v", p.running(), p.unresolved(), p.hadDiagnostic)
	}
	finishes := 0
	for _, e := range rec.events {
		if e.Type == event.TypeNodeFinished && e.NodeID == pass.NodeID {
			finishes++
		}
	}
	if finishes != 1 {
		t.Fatalf("already finished test emitted %d terminals", finishes)
	}
	if summary := s.Summary(); summary.Total != 8 || summary.Passed != 4 || summary.Failed != 2 || summary.Skipped != 2 {
		t.Fatalf("reconciled summary=%+v", summary)
	}
}

func TestReconcileNoInspectorDeclarationsAndFinalRetry(t *testing.T) {
	data, err := os.ReadFile("testdata/results.xml")
	if err != nil {
		t.Fatal(err)
	}
	s := engine.New()
	p := newRunParser("/PROJECT", s.Apply)
	if err := p.reconcile(data); err != nil {
		t.Fatal(err)
	}
	if summary := s.Summary(); summary.Total != 8 || summary.Failed != 2 {
		t.Fatalf("missing declarations were dropped: %+v", summary)
	}
	if path := p.files["bun:math.test.ts::suite:arithmetic@3#1::test:same+label@11#2"]; path != "/PROJECT/math.test.ts" {
		t.Fatalf("repaired node selection path=%q", path)
	}
	var rec parserRecorder
	p = newRunParser("/PROJECT", rec.emit)
	enterFile(t, p, "/PROJECT/a.test.ts")
	feed(t, p, time.Now(),
		`{"method":"TestReporter.found","params":{"id":1,"name":"retry","url":"/PROJECT/a.test.ts","line":2}}`,
		`{"method":"TestReporter.start","params":{"id":1}}`,
		`{"method":"LifecycleReporter.error","params":{"message":"earlier attempt"}}`,
		`{"method":"TestReporter.end","params":{"id":1,"status":"fail"}}`)
	final := `<testsuites><testsuite name="a.test.ts" file="a.test.ts"><testcase name="retry" file="a.test.ts" line="2" time="0.125"/></testsuite></testsuites>`
	if err := p.reconcile([]byte(final)); err != nil {
		t.Fatal(err)
	}
	e := rec.last(t, event.TypeNodeFinished, "bun:a.test.ts::test:retry@2#1")
	if e.Status != event.StatusPass || e.Failure != nil || e.DurationMs != 125 {
		t.Fatalf("final retry result=%+v", e)
	}
}

func TestReconcileMalformedReport(t *testing.T) {
	for _, data := range []string{"", `<testsuites>`, `<not-a-report/>`, `<testsuites><testsuite file="a.test.ts"><testcase name="bad time" time="NaN"/></testsuite></testsuites>`} {
		p := newRunParser("/PROJECT", func(event.Event) {})
		if err := p.reconcile([]byte(data)); err == nil {
			t.Fatalf("malformed final report accepted: %q", data)
		}
	}
	p := newRunParser("/PROJECT", func(event.Event) {})
	if err := p.reconcile([]byte(`<testsuites/>`)); err != nil {
		t.Fatalf("successful empty report: %v", err)
	}
	// XML-unescaping must not change the user-visible title or identity delimiters.
	var rec parserRecorder
	p = newRunParser("/PROJECT", rec.emit)
	data := `<testsuites><testsuite file="a space::name.test.ts"><testcase name="a &amp; b::c" line="1"><failure message="assertion &lt;detail&gt;"/></testcase></testsuite></testsuites>`
	if err := p.reconcile([]byte(data)); err != nil {
		t.Fatal(err)
	}
	e := rec.last(t, event.TypeNodeFinished, "bun:a space::name.test.ts::test:a+%26+b%3A%3Ac@1#1")
	if e.Status != event.StatusFail || !strings.Contains(e.Failure.Message, "assertion <detail>") {
		t.Fatalf("XML failure=%+v", e)
	}
}

func TestReconcileMissingTimeoutTerminal(t *testing.T) {
	var rec parserRecorder
	p := newRunParser("/PROJECT", rec.emit)
	enterFile(t, p, "/PROJECT/timeout.test.ts")
	feed(t, p, time.Now(),
		`{"method":"TestReporter.found","params":{"id":1,"name":"times out","url":"/PROJECT/timeout.test.ts","line":3}}`,
		`{"method":"TestReporter.start","params":{"id":1}}`)
	// Native Bun 1.3.5 XML distinguishes timeouts even when the inspector end is lost.
	report := `<testsuites><testsuite file="timeout.test.ts"><testcase name="times out" line="3" time="0.006653"><failure type="TimeoutError"/></testcase></testsuite></testsuites>`
	if err := p.reconcile([]byte(report)); err != nil {
		t.Fatal(err)
	}
	result := rec.last(t, event.TypeNodeFinished, "bun:timeout.test.ts::test:times+out@3#1")
	if result.Status != event.StatusError || result.DurationMs != 7 || result.Failure.Message != "Bun test timed out" || p.running() {
		t.Fatalf("reconciled timeout: %+v running=%v", result, p.running())
	}
}

func TestReconcileActiveRepeatWithSameFinalStatus(t *testing.T) {
	for _, status := range []event.Status{event.StatusPass, event.StatusFail} {
		t.Run(string(status), func(t *testing.T) {
			session := engine.New()
			parser := newRunParser("/PROJECT", session.Apply)
			enterFile(t, parser, "/PROJECT/a.test.ts")
			now := time.Unix(100, 0)
			feed(t, parser, now,
				`{"method":"TestReporter.found","params":{"id":1,"name":"repeated","url":"/PROJECT/a.test.ts","line":2}}`,
				`{"method":"TestReporter.start","params":{"id":1}}`)
			if status == event.StatusFail {
				feed(t, parser, now, `{"method":"LifecycleReporter.error","params":{"message":"first attempt"}}`)
			}
			feed(t, parser, now.Add(time.Millisecond),
				`{"method":"TestReporter.end","params":{"id":1,"status":"`+string(status)+`"}}`,
				`{"method":"TestReporter.start","params":{"id":1}}`)
			if status == event.StatusFail {
				feed(t, parser, now.Add(time.Millisecond), `{"method":"LifecycleReporter.error","params":{"message":"latest attempt"}}`)
			}
			// The second end event was lost, while the native report contains its result.
			failure := ""
			if status == event.StatusFail {
				failure = `<failure type="AssertionError"/>`
			}
			report := `<testsuites><testsuite file="a.test.ts"><testcase name="repeated" line="2" time="0.125">` + failure + `</testcase></testsuite></testsuites>`
			if err := parser.reconcile([]byte(report)); err != nil {
				t.Fatal(err)
			}
			node := session.Get("bun:a.test.ts::test:repeated@2#1")
			if node == nil || node.Status != status || node.DurationMs != 125 || parser.running() {
				t.Fatalf("active repeat not completed: node=%+v running=%v", node, parser.running())
			}
			if status == event.StatusFail && (node.Failure == nil || node.Failure.Message != "latest attempt") {
				t.Fatalf("repeat retained the earlier failure: %+v", node.Failure)
			}
			if root := session.Get("bun:a.test.ts"); root.Status != status {
				t.Fatalf("repeat left parent in %s", root.Status)
			}
		})
	}
}

func TestReconcileDuplicateCompletionOrderWithLostTerminal(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(map[bool]string{false: "complete", true: "lost-first-terminal"}[missing], func(t *testing.T) {
			session := engine.New()
			p := newRunParser("/PROJECT", session.Apply)
			enterFile(t, p, "/PROJECT/a.test.ts")
			now := time.Unix(100, 0)
			feed(t, p, now,
				`{"method":"TestReporter.found","params":{"id":1,"name":"same","url":"/PROJECT/a.test.ts","line":3}}`,
				`{"method":"TestReporter.found","params":{"id":2,"name":"same","url":"/PROJECT/a.test.ts","line":3}}`,
				`{"method":"TestReporter.start","params":{"id":1}}`,
				`{"method":"TestReporter.start","params":{"id":2}}`,
				`{"method":"TestReporter.end","params":{"id":2,"status":"fail"}}`)
			if !missing {
				feed(t, p, now, `{"method":"TestReporter.end","params":{"id":1,"status":"pass"}}`)
			}
			report := `<testsuites><testsuite file="a.test.ts"><testcase name="same" line="3"><failure/></testcase><testcase name="same" line="3"/></testsuite></testsuites>`
			if err := p.reconcile([]byte(report)); err != nil {
				t.Fatal(err)
			}
			for id, status := range map[string]event.Status{
				"bun:a.test.ts::test:same@3#1": event.StatusPass,
				"bun:a.test.ts::test:same@3#2": event.StatusFail,
			} {
				if node := session.Get(id); node == nil || node.Status != status {
					t.Fatalf("reassigned duplicate %s: %+v", id, node)
				}
			}
			if p.running() || p.unresolved() {
				t.Fatalf("lost terminal not repaired: active=%v", p.active)
			}
		})
	}
}

func TestReconcileLiveHelperOwnershipAcrossFiles(t *testing.T) {
	session := engine.New()
	p := newRunParser("/PROJECT", session.Apply)
	enterFile(t, p, "/PROJECT/a.test.ts")
	feed(t, p, time.Unix(100, 0),
		`{"method":"TestReporter.found","params":{"id":1,"name":"factory","type":"describe","url":"/PROJECT/helper.ts","line":2}}`,
		`{"method":"TestReporter.found","params":{"id":2,"parentId":1,"name":"case","url":"/PROJECT/helper.ts","line":3}}`,
		`{"method":"TestReporter.end","params":{"id":2,"status":"pass"}}`)
	enterFile(t, p, "/PROJECT/b.test.ts")
	feed(t, p, time.Unix(100, 0),
		`{"method":"TestReporter.found","params":{"id":3,"name":"factory","type":"describe","url":"/PROJECT/helper.ts","line":2}}`,
		`{"method":"TestReporter.found","params":{"id":4,"parentId":3,"name":"case","url":"/PROJECT/helper.ts","line":3}}`,
		`{"method":"TestReporter.end","params":{"id":4,"status":"fail"}}`)
	report := `<testsuites>
		<testsuite file="a.test.ts"><testsuite name="factory" line="2"><testcase name="case" line="3"/></testsuite></testsuite>
		<testsuite file="b.test.ts"><testsuite name="factory" line="2"><testcase name="case" line="3"><failure/></testcase></testsuite></testsuite>
	</testsuites>`
	if err := p.reconcile([]byte(report)); err != nil {
		t.Fatal(err)
	}
	for file, status := range map[string]event.Status{"a.test.ts": event.StatusPass, "b.test.ts": event.StatusFail} {
		id := "bun:" + file + "::suite:factory@2#1::test:case@3#1"
		node := session.Get(id)
		if node == nil || node.Status != status || node.Location.File != "/PROJECT/helper.ts" || node.Location.Line != 3 {
			t.Fatalf("helper lost identity, outcome or source: %+v", node)
		}
		if p.files[id] != "/PROJECT/"+file || p.files[node.ParentID] != "/PROJECT/"+file {
			t.Fatalf("helper selections do not own %s: %v", file, p.files)
		}
	}
	if summary := session.Summary(); summary.Total != 2 || summary.Passed != 1 || summary.Failed != 1 || p.unresolved() {
		t.Fatalf("helper ownership created phantom leaves: %+v", summary)
	}
}

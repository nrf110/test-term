package bun

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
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
	enterFile(t, p, "/PROJECT/other_test.js")
	feed(t, p, time.Unix(100, 0),
		`{"method":"TestReporter.found","params":{"id":10,"name":"waits for release","url":"/PROJECT/other_test.js","line":4}}`)
	enterFile(t, p, "/PROJECT/math.test.ts")
	now := time.Unix(100, 0)
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":1,"name":"arithmetic","type":"describe","url":"/PROJECT/math.test.ts","line":3}}`,
		`{"method":"TestReporter.found","params":{"id":2,"parentId":1,"name":"adds","url":"/PROJECT/math.test.ts","line":4}}`,
		`{"method":"TestReporter.found","params":{"id":3,"parentId":1,"name":"fails intentionally","url":"/PROJECT/math.test.ts","line":5}}`,
		`{"method":"TestReporter.found","params":{"id":4,"parentId":1,"name":"skipped","url":"/PROJECT/math.test.ts","line":6}}`,
		`{"method":"TestReporter.found","params":{"id":5,"parentId":1,"name":"future","url":"/PROJECT/math.test.ts","line":7}}`,
		`{"method":"TestReporter.found","params":{"id":6,"parentId":1,"name":"nested","type":"describe","url":"/PROJECT/math.test.ts","line":8}}`,
		`{"method":"TestReporter.found","params":{"id":7,"parentId":6,"name":"still adds","url":"/PROJECT/math.test.ts","line":9}}`,
		`{"method":"TestReporter.found","params":{"id":8,"parentId":1,"name":"same label","url":"/PROJECT/math.test.ts","line":11}}`,
		`{"method":"TestReporter.found","params":{"id":9,"parentId":1,"name":"same label","url":"/PROJECT/math.test.ts","line":11}}`,
		`{"method":"TestReporter.end","params":{"id":8,"status":"pass"}}`,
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

func TestReconcileEnrichesGenericLiveFailures(t *testing.T) {
	for _, scenario := range []struct {
		name, status, report, live, want string
		retry                            bool
	}{
		{
			name: "unexpected failing pass", status: "fail",
			report: `<failure message="test marked with .failing() did not throw" type="AssertionError"/>`,
			want:   "test marked with .failing() did not throw",
		},
		{
			name: "assertion count", status: "fail",
			report: `<failure message="Expected more assertions">received zero</failure>`,
			want:   "Expected more assertions\nreceived zero",
		},
		{
			name: "timeout reason", status: "timeout",
			report: `<error message="test exceeded its timeout" type="TimeoutError"/>`,
			want:   "test exceeded its timeout",
		},
		{
			name: "empty report detail", status: "fail",
			report: `<failure/>`, want: "Bun test failed",
		},
		{
			name: "retain inspector detail", status: "fail", live: "original live detail",
			report: `<failure message="report reason"/>`, want: "original live detail",
		},
		{
			name: "retain inspector message matching fallback", status: "fail", live: "Bun test failed",
			report: `<failure message="report reason"/>`, want: "Bun test failed",
		},
		{
			name: "retry resets prior detail", status: "fail", retry: true,
			report: `<failure message="latest report reason"/>`, want: "latest report reason",
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			session := engine.New()
			p := newRunParser("/PROJECT", session.Apply)
			enterFile(t, p, "/PROJECT/a.test.ts")
			now := time.Unix(100, 0)
			feed(t, p, now,
				`{"method":"TestReporter.found","params":{"id":1,"name":"native","url":"/PROJECT/a.test.ts","line":2}}`)
			if scenario.retry {
				feed(t, p, now,
					`{"method":"TestReporter.start","params":{"id":1}}`,
					`{"method":"LifecycleReporter.error","params":{"message":"earlier attempt"}}`,
					`{"method":"TestReporter.end","params":{"id":1,"status":"fail"}}`)
			}
			feed(t, p, now, `{"method":"TestReporter.start","params":{"id":1}}`)
			if scenario.live != "" {
				feed(t, p, now, fmt.Sprintf(`{"method":"LifecycleReporter.error","params":{"message":%q,"urls":["/PROJECT/a.test.ts"],"lineColumns":[4,8]}}`, scenario.live))
			}
			feed(t, p, now.Add(125*time.Millisecond),
				fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":1,"status":%q}}`, scenario.status))
			report := `<testsuites><testsuite file="a.test.ts"><testcase name="native" line="2" time="9">` +
				scenario.report + `</testcase></testsuite></testsuites>`
			if err := p.reconcile([]byte(report)); err != nil {
				t.Fatal(err)
			}
			node := session.Get("bun:a.test.ts::test:native@2#1")
			status := event.StatusFail
			if scenario.status == "timeout" {
				status = event.StatusError
			}
			if node == nil || node.Status != status || node.DurationMs != 125 || node.Failure == nil || node.Failure.Message != scenario.want {
				t.Fatalf("reconciled failure lost reason, status, or live timing: %+v", node)
			}
			if scenario.live != "" && (len(node.Failure.Frames) != 1 || node.Failure.Frames[0].Line != 4 || p.locs[node.ID].Line != 4) {
				t.Fatalf("reconciliation replaced inspector source detail: %+v", node)
			}
		})
	}
}

func TestReconcileCompletedDuplicateFailureDetail(t *testing.T) {
	const reason = "test marked with .failing() did not throw"
	for _, scenario := range []struct {
		name     string
		statuses [2]string
		reasons  [2]string
		live     [2]string
		want     [2]string
	}{
		{
			name: "expected-throw-then-unexpected-pass", statuses: [2]string{"pass", "fail"},
			reasons: [2]string{"", reason}, live: [2]string{"expected", ""},
			want: [2]string{"", reason},
		},
		{
			name: "unexpected-pass-then-expected-throw", statuses: [2]string{"fail", "pass"},
			reasons: [2]string{reason, ""}, live: [2]string{"", "expected"},
			want: [2]string{reason, ""},
		},
		{
			name: "different-failure-reasons-remain-unassigned", statuses: [2]string{"fail", "fail"},
			reasons: [2]string{"first assertion", "second assertion"},
			want:    [2]string{"Bun test failed", "Bun test failed"},
		},
		{
			name: "equivalent-failure-reasons-are-safe", statuses: [2]string{"fail", "fail"},
			reasons: [2]string{reason, reason},
			want:    [2]string{reason, reason},
		},
		{
			name: "retain-real-inspector-detail", statuses: [2]string{"fail", "pass"},
			reasons: [2]string{reason, ""}, live: [2]string{"original live detail", ""},
			want: [2]string{"original live detail", ""},
		},
		{
			name: "fallback-wording-is-not-fallback-provenance", statuses: [2]string{"fail", "pass"},
			reasons: [2]string{reason, ""}, live: [2]string{"Bun test failed", ""},
			want: [2]string{"Bun test failed", ""},
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			session := engine.New()
			p := newRunParser("/PROJECT", session.Apply)
			enterFile(t, p, "/PROJECT/a.test.ts")
			now := time.Unix(100, 0)
			for i, status := range scenario.statuses {
				id := i + 1
				feed(t, p, now,
					fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"name":"same","url":"/PROJECT/a.test.ts","line":2}}`, id),
					fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, id))
				if scenario.live[i] != "" {
					feed(t, p, now, fmt.Sprintf(`{"method":"LifecycleReporter.error","params":{"message":%q,"urls":["/PROJECT/a.test.ts"],"lineColumns":[8,9]}}`, scenario.live[i]))
				}
				feed(t, p, now.Add(time.Duration(id)*125*time.Millisecond),
					fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":%d,"status":%q}}`, id, status))
			}
			var report strings.Builder
			report.WriteString(`<testsuites><testsuite file="a.test.ts">`)
			// The native rows share every identity field. Reverse their order
			// to require status evidence rather than a positional assignment.
			for _, i := range []int{1, 0} {
				status := scenario.statuses[i]
				report.WriteString(`<testcase name="same" line="2" time="9">`)
				if status == "fail" {
					fmt.Fprintf(&report, `<failure type="AssertionError" message="%s"/>`, scenario.reasons[i])
				}
				report.WriteString(`</testcase>`)
			}
			report.WriteString(`</testsuite></testsuites>`)
			if err := p.reconcile([]byte(report.String())); err != nil {
				t.Fatal(err)
			}
			for i, status := range scenario.statuses {
				id := childIdentity("bun:a.test.ts", "test", "same", 2, i+1)
				node := session.Get(id)
				if node == nil || node.Status != event.Status(status) || node.DurationMs != int64(i+1)*125 {
					t.Fatalf("completed duplicate lost its status or live timing: %+v", node)
				}
				if status == "pass" {
					if node.Failure != nil {
						t.Fatalf("expected failure became a failing result: %+v", node.Failure)
					}
				} else if node.Failure == nil || node.Failure.Message != scenario.want[i] {
					t.Fatalf("duplicate received unproved failure detail: %+v, want %q", node.Failure, scenario.want[i])
				}
				if status == "fail" && scenario.live[i] != "" && (len(node.Failure.Frames) != 1 || node.Failure.Frames[0].Line != 8 || p.locs[id].Line != 8) {
					t.Fatalf("report replaced actual inspector source detail: %+v", node)
				}
			}
			if p.running() || p.unresolved() || p.hadDiagnostic {
				t.Fatal("completed duplicate reconciliation left invalid state")
			}
		})
	}
}

func TestReconcileCompletedDuplicateDetailAcrossSharedAncestry(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		counts  [2]int
		reasons [2]string
		want    [2]string
	}{
		{
			name: "only-coherent-assignments-prove-detail", counts: [2]int{2, 1},
			reasons: [2]string{"root reason", "nested reason"}, want: [2]string{"root reason", "nested reason"},
		},
		{
			name: "feasible-alternatives-retain-generic-detail", counts: [2]int{2, 2},
			reasons: [2]string{"root reason", "nested reason"}, want: [2]string{"Bun test failed", "Bun test failed"},
		},
		{
			name: "equivalent-reasons-across-feasible-ancestry", counts: [2]int{2, 2},
			reasons: [2]string{"same reason", "same reason"}, want: [2]string{"same reason", "same reason"},
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			session := engine.New()
			p := newRunParser("/PROJECT", session.Apply)
			enterFile(t, p, "/PROJECT/a.test.ts")
			now := time.Unix(100, 0)
			var tests []int
			nextID := 3
			for i, count := range scenario.counts {
				feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"name":"(unnamed)","type":"describe","url":"/PROJECT/a.test.ts","line":%d}}`, i+1, i+3))
				for range count {
					feed(t, p, now,
						fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"same","url":"/PROJECT/a.test.ts","line":2}}`, nextID, i+1),
						fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, nextID))
					feed(t, p, now.Add(time.Duration(nextID)*25*time.Millisecond),
						fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":%d,"status":"fail"}}`, nextID))
					tests = append(tests, nextID)
					nextID++
				}
			}
			var report strings.Builder
			report.WriteString(`<testsuites><testsuite file="a.test.ts">`)
			for i, count := range scenario.counts {
				if i == 1 {
					report.WriteString(`<testsuite name="(unnamed)">`)
				}
				for range count {
					fmt.Fprintf(&report, `<testcase name="same" line="2" time="9"><failure message="%s"/></testcase>`, scenario.reasons[i])
				}
			}
			report.WriteString(`</testsuite></testsuite></testsuites>`)
			if err := p.reconcile([]byte(report.String())); err != nil {
				t.Fatal(err)
			}
			for _, id := range tests {
				record := p.records[id]
				node := session.Get(record.stableID)
				parent := record.found.ParentID - 1
				if node == nil || node.Status != event.StatusFail || node.DurationMs != int64(id)*25 || node.ParentID != p.records[record.found.ParentID].stableID {
					t.Fatalf("shared ancestry changed live identity, status or duration: %+v", node)
				}
				if node.Failure == nil || node.Failure.Message != scenario.want[parent] {
					t.Fatalf("shared ancestry assigned unproved failure detail: %+v, want %q", node.Failure, scenario.want[parent])
				}
			}
		})
	}
}

func TestReconcileSupersededDuplicateFailureDetail(t *testing.T) {
	const reason = "test marked with .failing() did not throw"
	for _, scenario := range []struct {
		name     string
		statuses [2]string
		reasons  [2]string
		want     string
	}{
		{name: "superseded-failure-cannot-replace-later-pass", statuses: [2]string{"fail", "pass"}, reasons: [2]string{reason, ""}},
		{name: "latest-failure-can-be-enriched", statuses: [2]string{"pass", "fail"}, reasons: [2]string{"", reason}, want: reason},
		{name: "superseded-and-current-failures-remain-ambiguous", statuses: [2]string{"fail", "fail"}, reasons: [2]string{"earlier reason", "later reason"}, want: "Bun test failed"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			session := engine.New()
			p := newRunParser("/PROJECT", session.Apply)
			now := time.Unix(100, 0)
			var report strings.Builder
			report.WriteString(`<testsuites><testsuite file="a.test.ts">`)
			for i, status := range scenario.statuses {
				enterFile(t, p, "/PROJECT/a.test.ts")
				feed(t, p, now,
					fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"name":"same","url":"/PROJECT/a.test.ts","line":2}}`, i+1),
					fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, i+1))
				feed(t, p, now.Add(time.Duration(i+1)*125*time.Millisecond),
					fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":%d,"status":%q}}`, i+1, status))
				report.WriteString(`<testcase name="same" line="2" time="9">`)
				if status == "fail" {
					fmt.Fprintf(&report, `<failure message="%s"/>`, scenario.reasons[i])
				}
				report.WriteString(`</testcase>`)
			}
			report.WriteString(`</testsuite></testsuites>`)
			if err := p.reconcile([]byte(report.String())); err != nil {
				t.Fatal(err)
			}
			node := session.Get(childIdentity("bun:a.test.ts", "test", "same", 2, 1))
			if node == nil || node.Status != event.Status(scenario.statuses[1]) || node.DurationMs != 250 {
				t.Fatalf("superseded report changed current result or live duration: %+v", node)
			}
			if scenario.want == "" {
				if node.Failure != nil {
					t.Fatalf("superseded failure leaked into later pass: %+v", node.Failure)
				}
			} else if node.Failure == nil || node.Failure.Message != scenario.want {
				t.Fatalf("current result received unproved repeated failure detail: %+v", node.Failure)
			}
			if summary := session.Summary(); summary.Total != 1 {
				t.Fatalf("repeated declaration created extra leaves: %+v", summary)
			}
		})
	}
}

func TestReconcileConcurrentSourceAttribution(t *testing.T) {
	for _, unique := range []bool{false, true} {
		t.Run(fmt.Sprintf("unique-frame-%v", unique), func(t *testing.T) {
			var rec parserRecorder
			p := newRunParser("/PROJECT", rec.emit)
			enterFile(t, p, "/PROJECT/concurrent.test.ts")
			now := time.Unix(100, 0)
			feed(t, p, now,
				`{"method":"TestReporter.found","params":{"id":1,"name":"one","line":2,"url":"/PROJECT/concurrent.test.ts"}}`,
				`{"method":"TestReporter.found","params":{"id":2,"name":"two","line":6,"url":"/PROJECT/concurrent.test.ts"}}`,
				`{"method":"TestReporter.start","params":{"id":1}}`,
				`{"method":"TestReporter.start","params":{"id":2}}`,
				`{"method":"LifecycleReporter.error","params":{"message":"shared assertion","urls":["/PROJECT/concurrent.test.ts"],"lineColumns":[4,8]}}`,
				`{"method":"TestReporter.end","params":{"id":1,"status":"fail"}}`)
			if unique {
				feed(t, p, now,
					`{"method":"LifecycleReporter.error","params":{"message":"two failed","urls":["/PROJECT/concurrent.test.ts"],"lineColumns":[8,8]}}`)
			}
			report := `<testsuites><testsuite file="concurrent.test.ts">` +
				`<testcase name="one" line="2"><failure message="one failed"/></testcase>` +
				`<testcase name="two" line="6"><failure message="two failed"/></testcase>` +
				`</testsuite></testsuites>`
			if err := p.reconcile([]byte(report)); err != nil {
				t.Fatal(err)
			}
			id := "bun:concurrent.test.ts::test:two@6#1"
			line := 6
			if unique {
				line = 8
			}
			if loc := p.locs[id]; loc.Line != line {
				t.Fatalf("report repair selected shared source: %+v; want line %d", loc, line)
			}
			result := rec.last(t, event.TypeNodeFinished, id)
			if result.Status != event.StatusFail || result.Failure == nil || !strings.Contains(result.Failure.Message, "Concurrent Bun error context") || !strings.Contains(result.Failure.Message, "/PROJECT/concurrent.test.ts:4:8") {
				t.Fatalf("report repair lost shared failure context: %+v", result)
			}
			frames := result.Failure.Frames
			if unique && (len(frames) != 1 || frames[0].Line != 8) || !unique && len(frames) != 0 {
				t.Fatalf("report repair exposed an ambiguous editor target: %+v", frames)
			}
			if p.running() || p.unresolved() {
				t.Fatal("report repair left an unfinished test")
			}
		})
	}
}

func TestReconcileControlSuiteBoundariesWithLostTerminals(t *testing.T) {
	session := engine.New()
	p := newRunParser("/PROJECT", session.Apply)
	enterFile(t, p, "/PROJECT/control.test.ts")
	feed(t, p, time.Unix(100, 0),
		`{"method":"TestReporter.found","params":{"id":1,"name":"\u0000\u0000\u0000\u0000","type":"describe","url":"/PROJECT/control.test.ts","line":4}}`,
		`{"method":"TestReporter.found","params":{"id":2,"parentId":1,"name":"same","url":"/PROJECT/helper.ts","line":2}}`,
		`{"method":"TestReporter.found","params":{"id":3,"name":"\u0000","type":"describe","url":"/PROJECT/control.test.ts","line":5}}`,
		`{"method":"TestReporter.found","params":{"id":4,"parentId":3,"name":"\u0000","type":"describe","url":"/PROJECT/control.test.ts","line":6}}`,
		`{"method":"TestReporter.found","params":{"id":5,"parentId":4,"name":"\u0000","type":"describe","url":"/PROJECT/control.test.ts","line":7}}`,
		`{"method":"TestReporter.found","params":{"id":6,"parentId":5,"name":"same","url":"/PROJECT/helper.ts","line":2}}`)
	// Bun 1.3.5 writes both the numeric references and the original control
	// bytes. Flattening these decoded scopes with NUL makes both paths 9 NULs.
	report := `<testsuites><testsuite file="control.test.ts"><testsuite name="&#0;&#0;&#0;&#0;` + "\x00\x00\x00\x00" +
		`"><testcase name="same" line="2"/></testsuite><testsuite name="&#0;` + "\x00" +
		`"><testsuite name="&#0;` + "\x00" + `"><testsuite name="&#0;` + "\x00" +
		`"><testcase name="same" line="2"><failure message="nested failure"/></testcase></testsuite></testsuite></testsuite></testsuite></testsuites>`
	if err := p.reconcile([]byte(report)); err != nil {
		t.Fatal(err)
	}
	outer := childIdentity("bun:control.test.ts", "suite", "\x00\x00\x00\x00", 4, 1)
	nested := childIdentity("bun:control.test.ts", "suite", "\x00", 5, 1)
	middle := childIdentity(nested, "suite", "\x00", 6, 1)
	inner := childIdentity(middle, "suite", "\x00", 7, 1)
	for parent, want := range map[string]event.Status{outer: event.StatusPass, inner: event.StatusFail} {
		node := session.Get(childIdentity(parent, "test", "same", 2, 1))
		if node == nil || node.ParentID != parent || node.Status != want || node.Location == nil || node.Location.File != "/PROJECT/helper.ts" {
			t.Fatalf("control scope lost identity or outcome: %+v", node)
		}
		if want == event.StatusFail && (node.Failure == nil || node.Failure.Message != "nested failure") {
			t.Fatalf("control scope lost failure detail: %+v", node)
		}
	}
	for id, parent := range map[string]string{outer: "bun:control.test.ts", nested: "bun:control.test.ts", middle: nested, inner: middle} {
		if node := session.Get(id); node == nil || node.ParentID != parent || node.Kind != event.KindSuite {
			t.Fatalf("control suite hierarchy changed: %+v", node)
		}
	}
	if summary := session.Summary(); summary.Total != 2 || summary.Passed != 1 || summary.Failed != 1 || p.running() || p.unresolved() {
		t.Fatalf("control suite repair left incomplete outcomes: %+v", summary)
	}
}

func TestReconcileMissingDeclarationsAndFinalRetry(t *testing.T) {
	data, err := os.ReadFile("testdata/results.xml")
	if err != nil {
		t.Fatal(err)
	}
	s := engine.New()
	p := newRunParser("/PROJECT", s.Apply)
	if err := p.reconcile(data); err == nil || !strings.Contains(err.Error(), "unresolved Bun JUnit identity") {
		t.Fatalf("missing identities must not be fabricated: %v", err)
	}
	if summary := s.Summary(); summary.Total != 0 {
		t.Fatalf("XML created unproven declarations: %+v", summary)
	}
	for _, sourceKnown := range []bool{false, true} {
		t.Run(fmt.Sprintf("source-known-%v", sourceKnown), func(t *testing.T) {
			s := engine.New()
			p := newRunParser("/PROJECT", s.Apply)
			enterFile(t, p, "/PROJECT/a.test.ts")
			url, line := "", 0
			if sourceKnown {
				url, line = "/PROJECT/a.test.ts", 2
			}
			feed(t, p, time.Now(),
				fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":1,"name":"retry","url":%q,"line":%d}}`, url, line),
				`{"method":"TestReporter.start","params":{"id":1}}`,
				`{"method":"LifecycleReporter.error","params":{"message":"earlier attempt","urls":["/PROJECT/helper.ts"],"lineColumns":[10,1]}}`,
				`{"method":"TestReporter.end","params":{"id":1,"status":"fail"}}`)
			id := p.records[1].stableID
			if loc := p.locs[id]; loc.File != "/PROJECT/helper.ts" || loc.Line != 10 {
				t.Fatalf("failure did not establish its navigation target: %+v", loc)
			}
			final := fmt.Sprintf(`<testsuites><testsuite name="a.test.ts" file="a.test.ts"><testcase name="retry" file="a.test.ts" line="%d" time="0.125"/></testsuite></testsuites>`, line)
			if err := p.reconcile([]byte(final)); err != nil {
				t.Fatal(err)
			}
			if n := s.Get(id); n.Status != event.StatusPass || n.Failure != nil || n.DurationMs != 125 {
				t.Fatalf("final retry result=%+v", n)
			}
			loc, known := p.locs[id]
			if known != sourceKnown || sourceKnown && loc != (event.Location{File: url, Line: line}) {
				t.Fatalf("successful retry retained obsolete failure navigation: %+v known=%v", loc, known)
			}
		})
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
	enterFile(t, p, "/PROJECT/a space::name.test.ts")
	feed(t, p, time.Unix(100, 0),
		`{"method":"TestReporter.found","params":{"id":1,"name":"a & b::c","url":"/PROJECT/a space::name.test.ts","line":1}}`)
	data := `<testsuites><testsuite file="a space::name.test.ts"><testcase name="a &amp; b::c" line="1"><failure message="assertion &lt;detail&gt;"/></testcase></testsuite></testsuites>`
	if err := p.reconcile([]byte(data)); err != nil {
		t.Fatal(err)
	}
	e := rec.last(t, event.TypeNodeFinished, "bun:a space%3A%3Aname.test.ts::test:a+%26+b%3A%3Ac@1#1")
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

func TestReconcileDuplicateLostTerminalsRejectsCompletionOrder(t *testing.T) {
	var rec parserRecorder
	session := engine.New()
	p := newRunParser("/PROJECT", func(e event.Event) { rec.emit(e); session.Apply(e) })
	enterFile(t, p, "/PROJECT/a.test.ts")
	feed(t, p, time.Unix(100, 0),
		`{"method":"TestReporter.found","params":{"id":1,"name":"same","url":"/PROJECT/a.test.ts","line":3}}`,
		`{"method":"TestReporter.found","params":{"id":2,"name":"same","url":"/PROJECT/a.test.ts","line":3}}`,
		`{"method":"TestReporter.found","params":{"id":3,"name":"completed","url":"/PROJECT/a.test.ts","line":4}}`,
		`{"method":"TestReporter.end","params":{"id":3,"status":"pass"}}`,
		`{"method":"TestReporter.start","params":{"id":1}}`,
		`{"method":"TestReporter.start","params":{"id":2}}`)
	report := `<testsuites><testsuite file="a.test.ts">
		<testcase name="same" line="3"><failure/></testcase>
		<testcase name="same" line="3"/>
		<testcase name="completed" line="4"/>
	</testsuite></testsuites>`
	if err := p.reconcile([]byte(report)); err == nil || !strings.Contains(err.Error(), "ambiguous Bun JUnit outcomes") {
		t.Fatalf("ambiguous concurrent outcomes accepted: %v", err)
	}
	for _, id := range []string{"bun:a.test.ts::test:same@3#1", "bun:a.test.ts::test:same@3#2"} {
		if node := session.Get(id); node == nil || node.Status != event.StatusRunning {
			t.Fatalf("guessed a concurrent result for %s: %+v", id, node)
		}
	}
	if node := session.Get("bun:a.test.ts::test:completed@4#1"); node == nil || node.Status != event.StatusPass {
		t.Fatalf("lost completed live outcome: %+v", node)
	}
	if len(p.terminal) != 1 || len(p.active) != 2 {
		t.Fatalf("reconciliation changed unresolved results: terminal=%v active=%v", p.terminal, p.active)
	}
}

func TestReconcileDuplicateUnambiguousRemainingOutcomes(t *testing.T) {
	for _, status := range []event.Status{event.StatusPass, event.StatusFail} {
		t.Run(string(status), func(t *testing.T) {
			session := engine.New()
			p := newRunParser("/PROJECT", session.Apply)
			enterFile(t, p, "/PROJECT/a.test.ts")
			feed(t, p, time.Unix(100, 0),
				`{"method":"TestReporter.found","params":{"id":1,"name":"same","url":"/PROJECT/a.test.ts","line":3}}`,
				`{"method":"TestReporter.found","params":{"id":2,"name":"same","url":"/PROJECT/a.test.ts","line":3}}`,
				`{"method":"TestReporter.start","params":{"id":1}}`,
				`{"method":"TestReporter.start","params":{"id":2}}`)
			detail := ""
			if status == event.StatusFail {
				detail = `<failure message="same assertion"/>`
			}
			report := `<testsuites><testsuite file="a.test.ts"><testcase name="same" line="3" time="0.001">` + detail +
				`</testcase><testcase name="same" line="3" time="0.040">` + detail + `</testcase></testsuite></testsuites>`
			if err := p.reconcile([]byte(report)); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"bun:a.test.ts::test:same@3#1", "bun:a.test.ts::test:same@3#2"} {
				node := session.Get(id)
				if node == nil || node.Status != status || node.DurationMs != 0 {
					t.Fatalf("unambiguous outcome or unknowable duration for %s: %+v", id, node)
				}
				if status == event.StatusFail && (node.Failure == nil || node.Failure.Message != "same assertion") {
					t.Fatalf("lost unambiguous failure detail: %+v", node)
				}
			}
			if p.running() {
				t.Fatal("unambiguous duplicate results did not complete")
			}
		})
	}
}

func TestReconcileDuplicateFailureDetailsRemainAmbiguous(t *testing.T) {
	session := engine.New()
	p := newRunParser("/PROJECT", session.Apply)
	enterFile(t, p, "/PROJECT/a.test.ts")
	feed(t, p, time.Unix(100, 0),
		`{"method":"TestReporter.found","params":{"id":1,"name":"same","url":"/PROJECT/a.test.ts","line":3}}`,
		`{"method":"TestReporter.found","params":{"id":2,"name":"same","url":"/PROJECT/a.test.ts","line":3}}`,
		`{"method":"TestReporter.end","params":{"id":2,"status":"fail"}}`,
		`{"method":"TestReporter.start","params":{"id":1}}`)
	report := `<testsuites><testsuite file="a.test.ts">
		<testcase name="same" line="3"><failure message="one assertion"/></testcase>
		<testcase name="same" line="3"><failure message="another assertion"/></testcase>
	</testsuite></testsuites>`
	if err := p.reconcile([]byte(report)); err == nil || !strings.Contains(err.Error(), "ambiguous Bun JUnit failure detail") {
		t.Fatalf("assigned another duplicate's assertion: %v", err)
	}
	if node := session.Get("bun:a.test.ts::test:same@3#2"); node == nil || node.Status != event.StatusFail || node.Failure.Message != "Bun test failed" {
		t.Fatalf("completed duplicate changed: %+v", node)
	}
	if node := session.Get("bun:a.test.ts::test:same@3#1"); node == nil || node.Status != event.StatusRunning {
		t.Fatalf("unfinished duplicate received guessed detail: %+v", node)
	}
}

func TestReconcileMergedSuitesRequireLiveCaseIdentity(t *testing.T) {
	for _, missing := range []bool{true, false} {
		t.Run(map[bool]string{true: "lost-second-case", false: "live-second-case"}[missing], func(t *testing.T) {
			session := engine.New()
			p := newRunParser("/PROJECT", session.Apply)
			enterFile(t, p, "/PROJECT/a.test.ts")
			feed(t, p, time.Unix(100, 0),
				`{"method":"TestReporter.found","params":{"id":1,"name":"same","type":"describe","url":"/PROJECT/a.test.ts","line":2}}`,
				`{"method":"TestReporter.found","params":{"id":2,"parentId":1,"name":"first","url":"/PROJECT/a.test.ts","line":3}}`,
				`{"method":"TestReporter.end","params":{"id":2,"status":"pass"}}`,
				`{"method":"TestReporter.found","params":{"id":3,"name":"same","type":"describe","url":"/PROJECT/a.test.ts","line":4}}`)
			if !missing {
				feed(t, p, time.Unix(100, 0),
					`{"method":"TestReporter.found","params":{"id":4,"parentId":3,"name":"second","url":"/PROJECT/a.test.ts","line":5}}`,
					`{"method":"TestReporter.start","params":{"id":4}}`)
			}
			report := `<testsuites><testsuite file="a.test.ts"><testsuite name="same" line="2">
				<testcase name="first" line="3"/><testcase name="second" line="5"/>
			</testsuite></testsuite></testsuites>`
			err := p.reconcile([]byte(report))
			if missing {
				if err == nil || !strings.Contains(err.Error(), "unresolved Bun JUnit identity") {
					t.Fatalf("merged parent ambiguity accepted: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if node := session.Get("bun:a.test.ts::suite:same@2#1::test:second@5#1"); node != nil {
				t.Fatalf("invented parent for second case: %+v", node)
			}
			first := session.Get("bun:a.test.ts::suite:same@2#1::test:first@3#1")
			if first == nil || first.Status != event.StatusPass {
				t.Fatalf("completed first case changed: %+v", first)
			}
			second := session.Get("bun:a.test.ts::suite:same@4#1::test:second@5#1")
			if missing && second != nil {
				t.Fatalf("invented missing case identity: %+v", second)
			}
			if !missing && (second == nil || second.Status != event.StatusPass || p.running()) {
				t.Fatalf("safe live parent repair failed: %+v", second)
			}
		})
	}
}

func TestReconcileMissingHelperAndDuplicateIdentities(t *testing.T) {
	for _, scenario := range []struct {
		name   string
		found  []string
		report string
	}{
		{
			name: "helper-source",
			found: []string{
				`{"method":"TestReporter.found","params":{"id":1,"name":"factory","type":"describe","url":"/PROJECT/helper.ts","line":2}}`,
			},
			report: `<testsuite name="factory" line="2"><testcase name="case" file="a.test.ts" line="3"/></testsuite>`,
		},
		{
			name: "missing-suite",
			found: []string{
				`{"method":"TestReporter.found","params":{"id":2,"parentId":1,"name":"case","url":"/PROJECT/helper.ts","line":3}}`,
			},
			report: `<testsuite name="factory" line="2"><testcase name="case" line="3"/></testsuite>`,
		},
		{
			name: "missing-duplicate-occurrence",
			found: []string{
				`{"method":"TestReporter.found","params":{"id":1,"name":"same","url":"/PROJECT/a.test.ts","line":3}}`,
				`{"method":"TestReporter.end","params":{"id":1,"status":"pass"}}`,
			},
			report: `<testcase name="same" line="3"/><testcase name="same" line="3"/>`,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var rec parserRecorder
			p := newRunParser("/PROJECT", rec.emit)
			enterFile(t, p, "/PROJECT/a.test.ts")
			feed(t, p, time.Unix(100, 0), scenario.found...)
			before := len(rec.events)
			report := `<testsuites><testsuite file="a.test.ts">` + scenario.report + `</testsuite></testsuites>`
			if err := p.reconcile([]byte(report)); err == nil || !strings.Contains(err.Error(), "unresolved Bun JUnit identity") {
				t.Fatalf("unproven declaration accepted: %v", err)
			}
			if len(rec.events) != before {
				t.Fatalf("unproven declaration emitted events: %+v", rec.events[before:])
			}
		})
	}
}

func TestReconcileNativeControlWhitespaceTitles(t *testing.T) {
	// Attribute bytes follow Bun 1.3.5 escapeXml, including its duplicated
	// controls. Keep entity-looking strings and whitespace-distinct neighbors
	// together at identical source lines to expose lossy title matching.
	titles := []struct {
		name string
		attr string
	}{
		{"a\nb", "&#10;a\nb"},
		{"\na\nb", "&#10;&#10;\na\nb"},
		{"a\tb", "&#9;a\tb"},
		{"a\rb", "&#13;a\rb"},
		{"a\r\nb", "&#13;&#10;a\r\nb"},
		{"a\n\tb", "&#10;&#9;a\n\tb"},
		{"a\r\n\tb\nc", "&#13;&#10;&#9;&#10;a\r\n\tb\nc"},
		{"x\n&\ty\r\"z", "&#10;x\n&amp;&#9;&#13;\ty\r&quot;z"},
		{"a b", "a b"},
		{"ab", "ab"},
		{`a\nb`, `a\nb`},
		{"a&#10;b", "a&amp;#10;b"},
		{"&#10;", "&amp;#10;"},
		{"quotes\"'<>", "quotes&quot;&apos;&lt;&gt;"},
		{"a\x00b", "&#0;a\x00b"},
		{"a\x01b", "&#1;a\x01b"},
		{"a\x1bb", "&#27;a\x1bb"},
		{"a\x08&\x1fb", "&#8;a\x08&amp;&#31;\x1fb"},
		{"a\ufffeb", "a\ufffeb"},
		{"a\uffffb", "a\uffffb"},
		{"a&#1;b", "a&amp;#1;b"},
		{"\ue000", "\ue000"},
		{"\ue000\U00010001", "\ue000\U00010001"},
		{"\ue000\U00010000", "&#57344;\U00010000"},
		{"literal\\u0001", "literal\\u0001"},
	}
	for _, complete := range []bool{false, true} {
		t.Run(map[bool]string{false: "lost-terminals", true: "completed-live-results"}[complete], func(t *testing.T) {
			session := engine.New()
			var rec parserRecorder
			p := newRunParser("/PROJECT", func(e event.Event) { rec.emit(e); session.Apply(e) })
			enterFile(t, p, "/PROJECT/titles.test.ts")
			now := time.Unix(100, 0)
			found := func(id, parent, line int, name, kind string) {
				data, err := json.Marshal(map[string]any{
					"method": "TestReporter.found",
					"params": map[string]any{"id": id, "parentId": parent, "line": line, "name": name, "type": kind, "url": "/PROJECT/titles.test.ts"},
				})
				if err != nil {
					t.Fatal(err)
				}
				feed(t, p, now, string(data))
			}
			status := event.StatusPass
			failureXML := ""
			if complete {
				status = event.StatusFail
				failureXML = `<failure message="less detailed XML"/>`
			}
			var report strings.Builder
			report.WriteString(`<testsuites><testsuite file="titles.test.ts">`)
			want := map[string]string{}
			for i, title := range titles {
				base := i*5 + 1
				found(base, 0, 2, title.name, "describe")
				found(base+1, base, 3, "inner\r\n\t&\"suite", "describe")
				found(base+2, base+1, 4, title.name, "test")
				found(base+3, base+1, 4, "same", "test")
				found(base+4, 0, 4, title.name, "test")
				parent := childIdentity("bun:titles.test.ts", "suite", title.name, 2, 1)
				parent = childIdentity(parent, "suite", "inner\r\n\t&\"suite", 3, 1)
				want[childIdentity(parent, "test", title.name, 4, 1)] = title.name
				want[childIdentity(parent, "test", "same", 4, 1)] = "same"
				want[childIdentity("bun:titles.test.ts", "test", title.name, 4, 1)] = title.name
				for _, id := range []int{base + 2, base + 3, base + 4} {
					feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, id))
					if complete {
						feed(t, p, now,
							`{"method":"LifecycleReporter.error","params":{"message":"original live detail"}}`)
						feed(t, p, now.Add(125*time.Millisecond),
							fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":%d,"status":"fail"}}`, id))
					}
				}
				fmt.Fprintf(&report, `<testsuite name="%s"><testsuite name="%s"><testcase name="%s" line="4" time="0.250">%s</testcase><testcase name="same" line="4" time="0.250">%s</testcase></testsuite></testsuite><testcase name="%s" line="4" time="0.250">%s</testcase>`,
					title.attr, "&#13;&#10;&#9;inner\r\n\t&amp;&quot;suite", title.attr, failureXML, failureXML, title.attr, failureXML)
			}
			report.WriteString(`</testsuite></testsuites>`)
			if err := p.reconcile([]byte(report.String())); err != nil {
				t.Fatal(err)
			}
			for id, name := range want {
				node := session.Get(id)
				if node == nil || node.Name != name || node.Status != status || node.Location.File != "/PROJECT/titles.test.ts" || node.Location.Line != 4 {
					t.Fatalf("title identity, outcome or source changed for %q: %+v", name, node)
				}
				duration := int64(250)
				if complete {
					duration = 125
					if node.Failure == nil || node.Failure.Message != "original live detail" {
						t.Fatalf("replaced completed failure for %q: %+v", name, node.Failure)
					}
				}
				if node.DurationMs != duration {
					t.Fatalf("duration for %q = %d, want %d", name, node.DurationMs, duration)
				}
				finishes := 0
				for _, e := range rec.events {
					if e.Type == event.TypeNodeFinished && e.NodeID == id {
						finishes++
					}
				}
				if finishes != 1 {
					t.Fatalf("title %q emitted %d terminal events", name, finishes)
				}
			}
			if p.running() || p.unresolved() || p.hadDiagnostic {
				t.Fatalf("title repair left invalid state: running=%v unresolved=%v diagnostic=%v", p.running(), p.unresolved(), p.hadDiagnostic)
			}
		})
	}
}

func TestReconcileOmitsEmptySuiteNamesOnlyFromReportAncestry(t *testing.T) {
	session := engine.New()
	p := newRunParser("/PROJECT", session.Apply)
	enterFile(t, p, "/PROJECT/empty.test.ts")
	now := time.Unix(100, 0)
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":1,"type":"describe","url":"/PROJECT/empty.test.ts","line":2}}`,
		`{"method":"TestReporter.found","params":{"id":2,"parentId":1,"name":"named","type":"describe","url":"/PROJECT/empty.test.ts","line":3}}`,
		`{"method":"TestReporter.found","params":{"id":3,"parentId":2,"type":"describe","url":"/PROJECT/empty.test.ts","line":4}}`,
		`{"method":"TestReporter.found","params":{"id":4,"parentId":3,"url":"/PROJECT/empty.test.ts","line":5}}`,
		`{"method":"TestReporter.start","params":{"id":4}}`)
	report := `<testsuites><testsuite file="empty.test.ts"><testsuite name="named"><testcase name="" line="5" time="0.125"/></testsuite></testsuite></testsuites>`
	if err := p.reconcile([]byte(report)); err != nil {
		t.Fatal(err)
	}
	parent := childIdentity("bun:empty.test.ts", "suite", "", 2, 1)
	named := childIdentity(parent, "suite", "named", 3, 1)
	inner := childIdentity(named, "suite", "", 4, 1)
	id := childIdentity(inner, "test", "", 5, 1)
	for nodeID, name := range map[string]string{parent: "", named: "named", inner: "", id: ""} {
		node := session.Get(nodeID)
		if node == nil || node.Name != name || node.Status != event.StatusPass {
			t.Fatalf("lost original empty-name hierarchy %s: %+v", nodeID, node)
		}
	}
	node := session.Get(id)
	if node.ParentID != inner || node.DurationMs != 125 || node.Location.File != "/PROJECT/empty.test.ts" || node.Location.Line != 5 || p.running() {
		t.Fatalf("empty declaration result changed: %+v", node)
	}
	if summary := session.Summary(); summary.Total != 1 || summary.Passed != 1 {
		t.Fatalf("report invented empty-name declarations: %+v", summary)
	}
}

func TestReconcileAnonymousAndExplicitUnnamedParents(t *testing.T) {
	for _, scenario := range []struct {
		name, first, second, wantError string
		completed                      int
	}{
		{name: "identical-passing-outcomes"},
		{name: "ambiguous-outcomes", second: "<failure/>", wantError: "ambiguous Bun JUnit outcomes"},
		{name: "ambiguous-failure-ownership", first: `<failure message="one"/>`, second: `<failure message="two"/>`, wantError: "ambiguous Bun JUnit failure detail"},
		{name: "completed-outcomes-prove-ownership", second: "<failure/>", completed: 2},
		{name: "completed-failure-proves-remaining-pass", second: "<failure/>", completed: 1},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			session := engine.New()
			p := newRunParser("/PROJECT", session.Apply)
			enterFile(t, p, "/PROJECT/anonymous.test.ts")
			now := time.Unix(100, 0)
			feed(t, p, now,
				`{"method":"TestReporter.found","params":{"id":1,"name":"(unnamed)","type":"describe","url":"/PROJECT/anonymous.test.ts","line":2}}`,
				`{"method":"TestReporter.found","params":{"id":2,"parentId":1,"name":"same","url":"/PROJECT/anonymous.test.ts","line":5}}`,
				`{"method":"TestReporter.found","params":{"id":3,"name":"(unnamed)","type":"describe","url":"/PROJECT/anonymous.test.ts","line":3}}`,
				`{"method":"TestReporter.found","params":{"id":4,"parentId":3,"name":"same","url":"/PROJECT/anonymous.test.ts","line":5}}`)
			if scenario.completed > 0 {
				feed(t, p, now,
					`{"method":"TestReporter.start","params":{"id":2}}`,
					`{"method":"LifecycleReporter.error","params":{"message":"original live detail"}}`)
				feed(t, p, now.Add(125*time.Millisecond),
					`{"method":"TestReporter.end","params":{"id":2,"status":"fail"}}`)
			}
			if scenario.completed > 1 {
				feed(t, p, now,
					`{"method":"TestReporter.start","params":{"id":4}}`)
				feed(t, p, now.Add(250*time.Millisecond),
					`{"method":"TestReporter.end","params":{"id":4,"status":"pass"}}`)
			}
			report := `<testsuites><testsuite file="anonymous.test.ts"><testcase name="same" line="5">` + scenario.first +
				`</testcase><testsuite name="(unnamed)"><testcase name="same" line="5">` + scenario.second + `</testcase></testsuite></testsuite></testsuites>`
			err := p.reconcile([]byte(report))
			if scenario.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), scenario.wantError) {
					t.Fatalf("unproven anonymous ownership: %v", err)
				}
				for _, node := range collectNodes(session) {
					if node.Kind == event.KindTest && node.Status != event.StatusPending {
						t.Fatalf("ambiguous outcome was assigned: %+v", node)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for i, line := range []int{2, 3} {
				parent := childIdentity("bun:anonymous.test.ts", "suite", "(unnamed)", line, 1)
				id := childIdentity(parent, "test", "same", 5, 1)
				want := event.StatusPass
				if scenario.completed > 0 && i == 0 {
					want = event.StatusFail
				}
				node := session.Get(id)
				if node == nil || node.ParentID != parent || node.Status != want {
					t.Fatalf("anonymous/explicit parent identity changed: %+v", node)
				}
				duration := int64(0)
				if i < scenario.completed {
					duration = int64(125 * (i + 1))
				}
				if node.DurationMs != duration {
					t.Fatalf("anonymous/explicit duration=%d, want %d", node.DurationMs, duration)
				}
				if want == event.StatusFail && (node.Failure == nil || node.Failure.Message != "original live detail") {
					t.Fatalf("replaced completed failure detail: %+v", node.Failure)
				}
			}
		})
	}
}

func TestReconcileCompletedSiblingEvidenceAcrossDeclarationKeys(t *testing.T) {
	for _, scenario := range []struct {
		name                           string
		completed                      int
		omitSecondB, startB, wantError bool
	}{
		{name: "both-a-completed", completed: 3, startB: true},
		{name: "first-a-completed", completed: 1, startB: true},
		{name: "second-a-completed", completed: 2, startB: true},
		{name: "no-completed-evidence", startB: true, wantError: true},
		{name: "focused-b-omission", completed: 3, omitSecondB: true},
		{name: "executed-b-cannot-be-omitted", completed: 3, omitSecondB: true, startB: true, wantError: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			session := engine.New()
			var rec parserRecorder
			p := newRunParser("/PROJECT", func(e event.Event) { rec.emit(e); session.Apply(e) })
			enterFile(t, p, "/PROJECT/shared.test.ts")
			now := time.Unix(100, 0)
			feed(t, p, now,
				`{"method":"TestReporter.found","params":{"id":1,"type":"describe","name":"(unnamed)","url":"/PROJECT/shared.test.ts","line":3}}`,
				`{"method":"TestReporter.found","params":{"id":2,"type":"describe","name":"(unnamed)","url":"/PROJECT/shared.test.ts","line":4}}`,
				`{"method":"TestReporter.found","params":{"id":3,"parentId":1,"name":"a","url":"/PROJECT/shared.test.ts","line":2}}`,
				`{"method":"TestReporter.found","params":{"id":4,"parentId":1,"name":"b","url":"/PROJECT/shared.test.ts","line":2}}`,
				`{"method":"TestReporter.found","params":{"id":5,"parentId":2,"name":"a","url":"/PROJECT/shared.test.ts","line":2}}`,
				`{"method":"TestReporter.found","params":{"id":6,"parentId":2,"name":"b","url":"/PROJECT/shared.test.ts","line":2}}`,
				`{"method":"TestReporter.start","params":{"id":3}}`)
			if scenario.completed&1 != 0 {
				feed(t, p, now, `{"method":"LifecycleReporter.error","params":{"message":"original live a failure"}}`)
				feed(t, p, now.Add(125*time.Millisecond), `{"method":"TestReporter.end","params":{"id":3,"status":"fail"}}`)
			}
			if scenario.startB {
				feed(t, p, now, `{"method":"TestReporter.start","params":{"id":4}}`)
			}
			feed(t, p, now, `{"method":"TestReporter.start","params":{"id":5}}`)
			if scenario.completed&2 != 0 {
				feed(t, p, now.Add(250*time.Millisecond), `{"method":"TestReporter.end","params":{"id":5,"status":"pass"}}`)
			}
			if scenario.startB {
				feed(t, p, now, `{"method":"TestReporter.start","params":{"id":6}}`)
			}
			rootB := `<testcase name="b" line="2" time="0.500"/>`
			if scenario.omitSecondB {
				rootB = ""
			}
			report := `<testsuites><testsuite file="shared.test.ts"><testsuite name="(unnamed)"><testcase name="a" line="2"><failure type="AssertionError"/></testcase><testcase name="b" line="2" time="0.375"><failure message="recovered b failure"/></testcase></testsuite><testcase name="a" line="2"/>` + rootB + `</testsuite></testsuites>`
			before := len(rec.events)
			err := p.reconcile([]byte(report))
			if scenario.wantError {
				if err == nil || !strings.Contains(err.Error(), "Bun JUnit") {
					t.Fatalf("accepted unproven outcomes or an executed omission: %v", err)
				}
				if len(rec.events) != before {
					t.Fatalf("rejected reconciliation changed live results: %+v", rec.events[before:])
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for i, suiteLine := range []int{3, 4} {
				parent := childIdentity("bun:shared.test.ts", "suite", "(unnamed)", suiteLine, 1)
				aID := childIdentity(parent, "test", "a", 2, 1)
				bID := childIdentity(parent, "test", "b", 2, 1)
				a, b := session.Get(aID), session.Get(bID)
				wantA, wantB := event.StatusFail, event.StatusFail
				if i == 1 {
					wantA, wantB = event.StatusPass, event.StatusPass
					if scenario.omitSecondB {
						wantB = event.StatusSkip
					}
				}
				if a == nil || b == nil || a.Status != wantA || b.Status != wantB || a.ParentID != parent || b.ParentID != parent {
					t.Fatalf("shared completed evidence assigned wrong parent/outcome: a=%+v b=%+v", a, b)
				}
				if scenario.completed&(1<<i) != 0 {
					if a.DurationMs != int64((i+1)*125) {
						t.Fatalf("completed a duration changed: %+v", a)
					}
					if i == 0 && (a.Failure == nil || a.Failure.Message != "original live a failure") {
						t.Fatalf("completed a detail changed: %+v", a.Failure)
					}
					finishes := 0
					for _, e := range rec.events {
						if e.Type == event.TypeNodeFinished && e.NodeID == aID {
							finishes++
						}
					}
					if finishes != 1 {
						t.Fatalf("completed a received %d terminals", finishes)
					}
				}
				if i == 0 && (b.Failure == nil || b.Failure.Message != "recovered b failure" || b.DurationMs != 375) {
					t.Fatalf("missing b failure was not repaired: %+v", b)
				}
			}
			if p.running() || p.unresolved() {
				t.Fatalf("shared completed evidence left unfinished records")
			}
		})
	}
}

func TestReconcileConflictingCompletedSiblingEvidence(t *testing.T) {
	for _, structuralMarker := range []bool{false, true} {
		t.Run(fmt.Sprintf("structural-marker=%v", structuralMarker), func(t *testing.T) {
			session := engine.New()
			var rec parserRecorder
			p := newRunParser("/PROJECT", func(e event.Event) { rec.emit(e); session.Apply(e) })
			enterFile(t, p, "/PROJECT/shared.test.ts")
			now := time.Unix(100, 0)
			feed(t, p, now,
				`{"method":"TestReporter.found","params":{"id":1,"type":"describe","name":"(unnamed)","url":"/PROJECT/shared.test.ts","line":3}}`,
				`{"method":"TestReporter.found","params":{"id":2,"type":"describe","name":"(unnamed)","url":"/PROJECT/shared.test.ts","line":4}}`,
				`{"method":"TestReporter.found","params":{"id":3,"parentId":1,"name":"a","url":"/PROJECT/shared.test.ts","line":2}}`,
				`{"method":"TestReporter.found","params":{"id":4,"parentId":1,"name":"b","url":"/PROJECT/shared.test.ts","line":2}}`,
				`{"method":"TestReporter.found","params":{"id":5,"parentId":2,"name":"a","url":"/PROJECT/shared.test.ts","line":2}}`,
				`{"method":"TestReporter.found","params":{"id":6,"parentId":2,"name":"b","url":"/PROJECT/shared.test.ts","line":2}}`)
			statuses := []event.Status{event.StatusFail, event.StatusPass, event.StatusPass, event.StatusFail}
			for i, status := range statuses {
				id := i + 3
				start := now.Add(time.Duration(i) * time.Second)
				feed(t, p, start, fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, id))
				if status == event.StatusFail {
					feed(t, p, start, `{"method":"LifecycleReporter.error","params":{"message":"live failure"}}`)
				}
				feed(t, p, start.Add(125*time.Millisecond), fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":%d,"status":%q}}`, id, status))
			}
			marker := ""
			if structuralMarker {
				feed(t, p, now.Add(4*time.Second),
					`{"method":"TestReporter.found","params":{"id":7,"parentId":1,"name":"marker","url":"/PROJECT/shared.test.ts","line":5}}`)
				marker = `<testcase name="marker" line="5"/>`
			}
			report := `<testsuites><testsuite file="shared.test.ts">
				<testcase name="a" line="2"/><testcase name="b" line="2" time="0.375"/>
				<testsuite name="(unnamed)"><testcase name="a" line="2"><failure/></testcase>
				<testcase name="b" line="2" time="0.250"><failure message="report failure"/></testcase>` + marker +
				`</testsuite></testsuite></testsuites>`
			before := len(rec.events)
			err := p.reconcile([]byte(report))
			if !structuralMarker {
				// Each completed declaration key proves opposite ancestry.
				// Neither may authorize corrections to the other, regardless
				// of which key the map visits first.
				if err == nil || !strings.Contains(err.Error(), "ambiguous Bun JUnit outcomes") {
					t.Fatalf("conflicting completed evidence was accepted: %v", err)
				}
				if len(rec.events) != before {
					t.Fatalf("rejected reconciliation changed live results: %+v", rec.events[before:])
				}
				for i, status := range statuses {
					node := session.Get(p.records[i+3].stableID)
					if node == nil || node.Status != status || node.DurationMs != 125 {
						t.Fatalf("rejected report changed completed result: %+v", node)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			// The marker independently proves ancestry, so the mismatched
			// completed outcomes really are eligible for report correction.
			for _, want := range []struct {
				id       int
				status   event.Status
				duration int64
				failure  string
			}{
				{3, event.StatusFail, 125, "live failure"},
				{4, event.StatusFail, 250, "report failure"},
				{5, event.StatusPass, 125, ""},
				{6, event.StatusPass, 375, ""},
			} {
				node := session.Get(p.records[want.id].stableID)
				if node == nil || node.Status != want.status || node.DurationMs != want.duration ||
					want.failure == "" && node.Failure != nil || want.failure != "" && (node.Failure == nil || node.Failure.Message != want.failure) {
					t.Fatalf("independently identified result was not reconciled: %+v, want %+v", node, want)
				}
			}
		})
	}
}

func TestReconcileNativeExternalFilePrefixes(t *testing.T) {
	for _, scenario := range []struct {
		name, file, attr, fileID string
	}{
		{"inside-root", "/PROJECT/inside.test.ts", "inside.test.ts", "bun:inside.test.ts"},
		{"sibling-prefix", "/PROJECT-other/outside.test.ts", "-other/outside.test.ts", "bun:../PROJECT-other/outside.test.ts"},
		{"ordinary-outside", "/OTHER/outside.test.ts", "/OTHER/outside.test.ts", "bun:../OTHER/outside.test.ts"},
		{"sibling-control", "/PROJECT-other/x\x01&.test.ts", "&#1;-other/x\x01&amp;.test.ts", "bun:../PROJECT-other/x\x01&.test.ts"},
		{"outside-control", "/OTHER/x\x01&.test.ts", "&#1;/OTHER/x\x01&amp;.test.ts", "bun:../OTHER/x\x01&.test.ts"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			session := engine.New()
			p := newRunParser("/PROJECT", session.Apply)
			enterFile(t, p, scenario.file)
			message, err := json.Marshal(map[string]any{
				"method": "TestReporter.found",
				"params": map[string]any{"id": 1, "name": "native", "url": scenario.file, "line": 2},
			})
			if err != nil {
				t.Fatal(err)
			}
			feed(t, p, time.Unix(100, 0), string(message))
			report := `<testsuites><testsuite file="` + scenario.attr + `"><testcase name="native" line="2"/></testsuite></testsuites>`
			if err := p.reconcile([]byte(report)); err != nil {
				t.Fatal(err)
			}
			node := session.Get(childIdentity(scenario.fileID, "test", "native", 2, 1))
			if node == nil || node.Status != event.StatusPass || node.ParentID != scenario.fileID || node.Location == nil || node.Location.File != scenario.file {
				t.Fatalf("report serialization changed physical identity: %+v", node)
			}
			if p.hadDiagnostic || p.running() || p.unresolved() {
				t.Fatalf("native external report left unresolved state")
			}
		})
	}
}

func TestReconcileEquivalentAncestriesAtNativeScale(t *testing.T) {
	for _, scenario := range []struct {
		complete, constrained bool
	}{
		{},
		{complete: true},
		{constrained: true},
		{complete: true, constrained: true},
	} {
		t.Run(fmt.Sprintf("complete=%v/constrained=%v", scenario.complete, scenario.constrained), func(t *testing.T) {
			var rec parserRecorder
			p := newRunParser("/PROJECT", rec.emit)
			enterFile(t, p, "/PROJECT/equivalent.test.ts")
			now := time.Unix(100, 0)
			const count = 2400
			for n := range count {
				suiteID, testID := n*2+1, n*2+2
				feed(t, p, now,
					fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"name":"(unnamed)","type":"describe","url":"/PROJECT/equivalent.test.ts","line":2}}`, suiteID),
					fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"same","url":"/PROJECT/equivalent.test.ts","line":5}}`, testID, suiteID),
					fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, testID))
				if scenario.complete {
					feed(t, p, now.Add(125*time.Millisecond),
						fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":%d,"status":"pass"}}`, testID))
				}
			}
			rootID := childIdentity("bun:equivalent.test.ts", "test", "same", 5, 1)
			if scenario.constrained {
				feed(t, p, now,
					fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"name":"same","url":"/PROJECT/equivalent.test.ts","line":5}}`, count*2+1),
					fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, count*2+1))
				if scenario.complete {
					feed(t, p, now.Add(125*time.Millisecond),
						fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":%d,"status":"pass"}}`, count*2+1))
				}
			}
			// Anonymous and explicitly named "(unnamed)" suites have the same
			// inspector ancestry but split into two paths in the native report.
			var report strings.Builder
			report.WriteString(`<testsuites><testsuite file="equivalent.test.ts">`)
			if scenario.constrained {
				// One constrained root declaration connects to only the root
				// report path, disabling the wholly equivalent fast path.
				report.WriteString(`<testcase name="same" line="5" time="0.900"/>`)
			}
			for n := range count {
				if n == count/2 {
					report.WriteString(`<testsuite name="(unnamed)">`)
				}
				report.WriteString(`<testcase name="same" line="5" time="0.900"/>`)
			}
			report.WriteString(`</testsuite></testsuite></testsuites>`)
			if err := p.reconcile([]byte(report.String())); err != nil {
				t.Fatal(err)
			}
			finished := make(map[string]int, count)
			for _, e := range rec.events {
				if e.Type == event.TypeNodeFinished {
					finished[e.NodeID]++
				}
			}
			ids := make([]string, 0, count+1)
			if scenario.constrained {
				ids = append(ids, rootID)
			}
			for n := range count {
				parent := childIdentity("bun:equivalent.test.ts", "suite", "(unnamed)", 2, n+1)
				ids = append(ids, childIdentity(parent, "test", "same", 5, 1))
			}
			for _, id := range ids {
				result, ok := p.terminal[id]
				duration := int64(0)
				if scenario.complete {
					duration = 125
				}
				if !ok || result.Status != event.StatusPass || result.DurationMs != duration || result.Failure != nil {
					t.Fatalf("wrong equivalent declaration outcome for %s: %+v", id, result)
				}
				if finished[id] != 1 {
					t.Fatalf("equivalent declaration %s emitted %d terminal events", id, finished[id])
				}
			}
			if p.running() || p.unresolved() {
				t.Fatal("equivalent ancestry repair left unfinished declarations")
			}
		})
	}
}

func TestReconcileConstrainedEquivalentGroupOutcomes(t *testing.T) {
	for _, scenario := range []struct {
		name                        string
		split, complete, othersFail bool
		alternateDetail, wantError  string
	}{
		{name: "constrained-root-proves-failure"},
		{name: "equivalent-identical-failures", split: true, othersFail: true},
		{name: "ambiguous-outcomes", split: true, wantError: "ambiguous Bun JUnit outcomes"},
		{name: "ambiguous-failure-detail", split: true, othersFail: true, alternateDetail: "different assertion", wantError: "ambiguous Bun JUnit failure detail"},
		{name: "completed-outcomes-prove-ownership", split: true, complete: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var rec parserRecorder
			p := newRunParser("/PROJECT", rec.emit)
			enterFile(t, p, "/PROJECT/constrained.test.ts")
			now := time.Unix(100, 0)
			const count = 16
			for n := range count {
				suiteID, testID := n*2+1, n*2+2
				feed(t, p, now,
					fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"name":"(unnamed)","type":"describe","url":"/PROJECT/constrained.test.ts","line":2}}`, suiteID),
					fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"same","url":"/PROJECT/constrained.test.ts","line":5}}`, testID, suiteID))
				if scenario.complete {
					feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, testID))
					feed(t, p, now.Add(75*time.Millisecond), fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":%d,"status":"pass"}}`, testID))
				}
			}
			feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"name":"same","url":"/PROJECT/constrained.test.ts","line":5}}`, count*2+1))
			if scenario.complete {
				feed(t, p, now,
					fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, count*2+1),
					`{"method":"LifecycleReporter.error","params":{"message":"original live assertion"}}`)
				feed(t, p, now.Add(75*time.Millisecond), fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":%d,"status":"fail"}}`, count*2+1))
			}
			var report strings.Builder
			report.WriteString(`<testsuites><testsuite file="constrained.test.ts"><testcase name="same" line="5" time="0.125"><failure message="same assertion"/></testcase>`)
			for n := range count {
				if n == 0 && !scenario.split || n == count/2 && scenario.split {
					report.WriteString(`<testsuite name="(unnamed)">`)
				}
				report.WriteString(`<testcase name="same" line="5" time="0.125">`)
				if scenario.othersFail {
					detail := "same assertion"
					if n == count-1 && scenario.alternateDetail != "" {
						detail = scenario.alternateDetail
					}
					fmt.Fprintf(&report, `<failure message="%s"/>`, detail)
				}
				report.WriteString(`</testcase>`)
			}
			report.WriteString(`</testsuite></testsuite></testsuites>`)
			err := p.reconcile([]byte(report.String()))
			if scenario.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), scenario.wantError) {
					t.Fatalf("unproven duplicate ownership: %v", err)
				}
				for _, e := range rec.events {
					if e.Type == event.TypeNodeFinished {
						t.Fatalf("ambiguous reconciliation emitted an outcome: %+v", e)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for n := range count + 1 {
				id := childIdentity("bun:constrained.test.ts", "test", "same", 5, 1)
				status, duration, message := event.StatusFail, int64(125), "same assertion"
				if n < count {
					parent := childIdentity("bun:constrained.test.ts", "suite", "(unnamed)", 2, n+1)
					id = childIdentity(parent, "test", "same", 5, 1)
					status, duration = event.StatusPass, 0
					if scenario.othersFail {
						status = event.StatusFail
					}
				} else if scenario.split {
					duration = 0
				}
				if scenario.complete {
					duration = 75
					message = "original live assertion"
				}
				result, ok := p.terminal[id]
				if !ok || result.Status != status || result.DurationMs != duration {
					t.Fatalf("wrong constrained/equivalent result for %s: %+v", id, result)
				}
				if status == event.StatusFail && (result.Failure == nil || result.Failure.Message != message) {
					t.Fatalf("wrong constrained/equivalent failure for %s: %+v", id, result.Failure)
				}
			}
			if p.running() || p.unresolved() {
				t.Fatal("constrained/equivalent repair left unfinished declarations")
			}
		})
	}
}

func TestReconcileNearest64ScopesIncludesAnonymousScopes(t *testing.T) {
	session := engine.New()
	p := newRunParser("/PROJECT", session.Apply)
	enterFile(t, p, "/PROJECT/deep.test.ts")
	now := time.Unix(100, 0)
	parentID := "bun:deep.test.ts"
	var report strings.Builder
	report.WriteString(`<testsuites><testsuite file="deep.test.ts">`)
	reportScopes := 0
	for depth := 1; depth <= 65; depth++ {
		name := fmt.Sprintf("scope%d", depth)
		if depth == 2 || depth == 40 {
			name = "(unnamed)"
		}
		data, err := json.Marshal(map[string]any{
			"method": "TestReporter.found",
			"params": map[string]any{"id": depth, "parentId": depth - 1, "name": name, "type": "describe", "url": "/PROJECT/deep.test.ts", "line": depth},
		})
		if err != nil {
			t.Fatal(err)
		}
		feed(t, p, now, string(data))
		parentID = childIdentity(parentID, "suite", name, depth, 1)
		if depth > 1 && depth != 2 && depth != 40 {
			fmt.Fprintf(&report, `<testsuite name="%s">`, name)
			reportScopes++
		}
	}
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":66,"parentId":65,"name":"ok","url":"/PROJECT/deep.test.ts","line":66}}`,
		`{"method":"TestReporter.start","params":{"id":66}}`)
	report.WriteString(`<testcase name="ok" line="66" time="0.125"/>`)
	report.WriteString(strings.Repeat("</testsuite>", reportScopes+1))
	report.WriteString("</testsuites>")
	if err := p.reconcile([]byte(report.String())); err != nil {
		t.Fatal(err)
	}
	node := session.Get(childIdentity(parentID, "test", "ok", 66, 1))
	if node == nil || node.Status != event.StatusPass || node.ParentID != parentID || node.DurationMs != 125 || p.running() {
		t.Fatalf("deep result lost full live ancestry: %+v", node)
	}
	for depth := 65; depth > 0; depth-- {
		parent := session.Get(node.ParentID)
		if parent == nil || parent.Kind != event.KindSuite || parent.Status != event.StatusPass {
			t.Fatalf("lost live suite at depth %d: %+v", depth, parent)
		}
		node = parent
	}
}

func TestReconcileNativeControlFileAttributes(t *testing.T) {
	files := []struct{ inspector, entrypoint, attribute string }{
		{"/PROJECT/control\x01.test.ts", "/PROJECT/control\x01.test.ts", "&#1;control\x01.test.ts"},
		{"/PROJECT/control.test.ts", "/PROJECT/control.test.ts", "control.test.ts"},
		{"/PROJECT/%26%231%3Bcontrol.test.ts", "/PROJECT/%26%231%3Bcontrol.test.ts", "%26%231%3Bcontrol.test.ts"},
		{"file:///PROJECT/control%02%26.test.ts", "/PROJECT/control\x02&.test.ts", "&#2;control\x02&amp;.test.ts"},
		{"file:literal\x03.test.ts", "/PROJECT/file:literal\x03.test.ts", "&#3;file:literal\x03.test.ts"},
		{"../outside\x04.test.ts", "/outside\x04.test.ts", "&#4;/outside\x04.test.ts"},
		{"/PROJECT/sub\x05/file.test.ts", "/PROJECT/sub\x05/file.test.ts", "&#5;sub\x05/file.test.ts"},
	}
	session := engine.New()
	p := newRunParser("/PROJECT", session.Apply)
	var report strings.Builder
	report.WriteString("<testsuites>")
	for i, file := range files {
		enterFile(t, p, file.entrypoint)
		data, err := json.Marshal(map[string]any{
			"method": "TestReporter.found",
			"params": map[string]any{"id": i + 1, "name": "same", "url": file.inspector, "line": 3},
		})
		if err != nil {
			t.Fatal(err)
		}
		feed(t, p, time.Unix(100, 0), string(data))
		fmt.Fprintf(&report, `<testsuite file="%s"><testcase name="same" line="3"/></testsuite>`, file.attribute)
	}
	report.WriteString("</testsuites>")
	if err := p.reconcile([]byte(report.String())); err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		fileID, _, err := fileIdentity("/PROJECT", file.entrypoint)
		if err != nil {
			t.Fatal(err)
		}
		id := childIdentity(fileID, "test", "same", 3, 1)
		node := session.Get(id)
		if node == nil || node.Status != event.StatusPass || node.Location == nil || node.Location.File != file.entrypoint || p.files[id] != file.entrypoint {
			t.Fatalf("serialized control file confused source/ownership for %q: %+v runnable=%q", file.entrypoint, node, p.files[id])
		}
	}
}

func TestReconcileUnnamedScopesRespectDistinctParentConstraints(t *testing.T) {
	for _, failOuter := range []bool{true, false} {
		t.Run(fmt.Sprintf("fail-outer=%v", failOuter), func(t *testing.T) {
			session := engine.New()
			p := newRunParser("/PROJECT", session.Apply)
			enterFile(t, p, "/PROJECT/parents.test.ts")
			feed(t, p, time.Unix(100, 0),
				`{"method":"TestReporter.found","params":{"id":1,"name":"(unnamed)","type":"describe","url":"/PROJECT/parents.test.ts","line":2}}`,
				`{"method":"TestReporter.found","params":{"id":2,"parentId":1,"name":"same","url":"/PROJECT/parents.test.ts","line":8}}`,
				`{"method":"TestReporter.found","params":{"id":3,"parentId":1,"name":"(unnamed)","type":"describe","url":"/PROJECT/parents.test.ts","line":3}}`,
				`{"method":"TestReporter.found","params":{"id":4,"parentId":3,"name":"same","url":"/PROJECT/parents.test.ts","line":8}}`)
			outerDetail, innerDetail := "", ""
			if failOuter {
				outerDetail = `<failure message="outer failure"/>`
			} else {
				innerDetail = `<failure message="inner failure"/>`
			}
			report := `<testsuites><testsuite file="parents.test.ts"><testsuite name="(unnamed)">
				<testcase name="same" line="8" time="0.125">` + outerDetail + `</testcase>
				<testsuite name="(unnamed)"><testcase name="same" line="8" time="0.250">` + innerDetail + `</testcase></testsuite>
			</testsuite></testsuite></testsuites>`
			if err := p.reconcile([]byte(report)); err != nil {
				t.Fatal(err)
			}
			outer := childIdentity("bun:parents.test.ts", "suite", "(unnamed)", 2, 1)
			inner := childIdentity(outer, "suite", "(unnamed)", 3, 1)
			for i, parent := range []string{outer, inner} {
				want := event.StatusPass
				message := "inner failure"
				if i == 0 {
					message = "outer failure"
				}
				if (i == 0) == failOuter {
					want = event.StatusFail
				}
				node := session.Get(childIdentity(parent, "test", "same", 8, 1))
				if node == nil || node.Status != want || node.ParentID != parent || node.DurationMs != int64(125*(i+1)) {
					t.Fatalf("distinct parent lost proven outcome: %+v", node)
				}
				if want == event.StatusFail && (node.Failure == nil || node.Failure.Message != message) {
					t.Fatalf("distinct parent lost proven failure detail: %+v", node.Failure)
				}
			}
		})
	}
}

func TestReconcileDisjointDuplicateAncestries(t *testing.T) {
	for _, complete := range []bool{false, true} {
		t.Run(fmt.Sprintf("complete=%v", complete), func(t *testing.T) {
			session := engine.New()
			p := newRunParser("/PROJECT", session.Apply)
			enterFile(t, p, "/PROJECT/duplicates.test.ts")
			now := time.Unix(100, 0)
			const count = 16
			for n := range count * 2 {
				name := "A"
				if n%2 != 0 {
					name = "B"
				}
				suiteID, testID := n*2+1, n*2+2
				feed(t, p, now,
					fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"name":%q,"type":"describe","url":"/PROJECT/duplicates.test.ts","line":2}}`, suiteID, name),
					fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"same","url":"/PROJECT/duplicates.test.ts","line":3}}`, testID, suiteID),
					fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, testID))
				if n < 2 || complete {
					status := "fail"
					if n == 0 {
						status = "pass"
					} else if n%2 != 0 && n > 1 {
						status = "skip"
					}
					feed(t, p, now.Add(time.Duration(25+n)*time.Millisecond),
						fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":%d,"status":%q}}`, testID, status))
				}
			}
			var report strings.Builder
			report.WriteString(`<testsuites><testsuite file="duplicates.test.ts"><testsuite name="A">`)
			report.WriteString(`<testcase name="same" line="3" time="0.900"/>`)
			for n := 1; n < count; n++ {
				report.WriteString(`<testcase name="same" line="3" time="0.900"><failure message="A assertion"/></testcase>`)
			}
			report.WriteString(`</testsuite><testsuite name="B">`)
			report.WriteString(`<testcase name="same" line="3" time="0.900"><failure message="B assertion"/></testcase>`)
			for n := 1; n < count; n++ {
				report.WriteString(`<testcase name="same" line="3" time="0.900"><skipped/></testcase>`)
			}
			report.WriteString(`</testsuite></testsuite></testsuites>`)
			if err := p.reconcile([]byte(report.String())); err != nil {
				t.Fatal(err)
			}
			for n := range count * 2 {
				name, want := "A", event.StatusFail
				if n == 0 {
					want = event.StatusPass
				} else if n%2 != 0 {
					name = "B"
					if n > 1 {
						want = event.StatusSkip
					}
				}
				parent := childIdentity("bun:duplicates.test.ts", "suite", name, 2, n/2+1)
				id := childIdentity(parent, "test", "same", 3, 1)
				node := session.Get(id)
				if node == nil || node.ParentID != parent || node.Status != want {
					t.Fatalf("wrong outcome for duplicate %d: %+v", n, node)
				}
				wantDuration := int64(0)
				if n < 2 || complete {
					wantDuration = int64(25 + n)
				}
				if node.DurationMs != wantDuration {
					t.Fatalf("duplicate %d duration=%d, want %d", n, node.DurationMs, wantDuration)
				}
				if want == event.StatusFail && (node.Failure == nil || node.Failure.Message != name+" assertion") {
					t.Fatalf("lost ancestry-specific failure: %+v", node)
				}
			}
			if p.running() {
				t.Fatal("missing terminals were not repaired")
			}
		})
	}
}

func TestReconcileDisjointDuplicatesKeepUnnamedOverlap(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		complete bool
		failure  bool
	}{
		{name: "identical-missing-outcomes"},
		{name: "ambiguous-missing-outcomes", failure: true},
		{name: "completed-outcomes", complete: true, failure: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			session := engine.New()
			p := newRunParser("/PROJECT", session.Apply)
			enterFile(t, p, "/PROJECT/overlap.test.ts")
			now := time.Unix(100, 0)
			feed(t, p, now,
				`{"method":"TestReporter.found","params":{"id":1,"name":"A","type":"describe","url":"/PROJECT/overlap.test.ts","line":2}}`,
				`{"method":"TestReporter.found","params":{"id":2,"parentId":1,"name":"(unnamed)","type":"describe","url":"/PROJECT/overlap.test.ts","line":3}}`,
				`{"method":"TestReporter.found","params":{"id":3,"parentId":2,"name":"same","url":"/PROJECT/overlap.test.ts","line":8}}`,
				`{"method":"TestReporter.found","params":{"id":4,"parentId":1,"name":"(unnamed)","type":"describe","url":"/PROJECT/overlap.test.ts","line":4}}`,
				`{"method":"TestReporter.found","params":{"id":5,"parentId":4,"name":"same","url":"/PROJECT/overlap.test.ts","line":8}}`,
				`{"method":"TestReporter.found","params":{"id":6,"name":"B","type":"describe","url":"/PROJECT/overlap.test.ts","line":5}}`,
				`{"method":"TestReporter.found","params":{"id":7,"parentId":6,"name":"same","url":"/PROJECT/overlap.test.ts","line":8}}`,
				`{"method":"TestReporter.found","params":{"id":8,"parentId":6,"name":"same","url":"/PROJECT/overlap.test.ts","line":8}}`)
			if scenario.complete {
				feed(t, p, now,
					`{"method":"TestReporter.end","params":{"id":3,"status":"fail"}}`,
					`{"method":"TestReporter.end","params":{"id":5,"status":"pass"}}`)
			}
			detail := ""
			if scenario.failure {
				detail = `<failure message="ambiguous A assertion"/>`
			}
			report := `<testsuites><testsuite file="overlap.test.ts"><testsuite name="A">
				<testcase name="same" line="8"/>
				<testsuite name="(unnamed)"><testcase name="same" line="8">` + detail + `</testcase></testsuite>
				</testsuite><testsuite name="B">
				<testcase name="same" line="8"><skipped/></testcase>
				<testcase name="same" line="8"><skipped/></testcase>
				</testsuite></testsuite></testsuites>`
			err := p.reconcile([]byte(report))
			if scenario.failure && !scenario.complete {
				if err == nil || !strings.Contains(err.Error(), "ambiguous Bun JUnit outcomes") {
					t.Fatalf("unnamed overlap was partitioned into guessed owners: %v", err)
				}
				for _, node := range collectNodes(session) {
					if node.Kind == event.KindTest && node.Status != event.StatusPending {
						t.Fatalf("rejected reconciliation emitted an outcome: %+v", node)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			parentA := childIdentity("bun:overlap.test.ts", "suite", "A", 2, 1)
			for i, line := range []int{3, 4} {
				parent := childIdentity(parentA, "suite", "(unnamed)", line, 1)
				want := event.StatusPass
				if scenario.complete && i == 0 {
					want = event.StatusFail
				}
				if node := session.Get(childIdentity(parent, "test", "same", 8, 1)); node == nil || node.ParentID != parent || node.Status != want {
					t.Fatalf("overlapping anonymous identity changed: %+v", node)
				}
			}
			parentB := childIdentity("bun:overlap.test.ts", "suite", "B", 5, 1)
			for occurrence := 1; occurrence <= 2; occurrence++ {
				id := childIdentity(parentB, "test", "same", 8, occurrence)
				if node := session.Get(id); node == nil || node.ParentID != parentB || node.Status != event.StatusSkip {
					t.Fatalf("disjoint named duplicate changed: %+v", node)
				}
			}
		})
	}
}

func TestReconcileFocusedDuplicateOmissions(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		actions   []string
		report    string
		want      []event.Status
		wantError bool
	}{
		{
			name: "completed-first",
			actions: []string{
				`{"method":"TestReporter.start","params":{"id":1}}`,
				`{"method":"TestReporter.end","params":{"id":1,"status":"pass"}}`,
			},
			report: `<testcase name="same" line="2" time="0.900"/>`,
			want:   []event.Status{event.StatusPass, event.StatusSkip, event.StatusSkip},
		},
		{
			name:    "lost-second-terminal",
			actions: []string{`{"method":"TestReporter.start","params":{"id":2}}`},
			report:  `<testcase name="same" line="2" time="0.125"/>`,
			want:    []event.Status{event.StatusSkip, event.StatusPass, event.StatusSkip},
		},
		{
			name: "active-retry-changes-status",
			actions: []string{
				`{"method":"TestReporter.end","params":{"id":2,"status":"pass"}}`,
				`{"method":"TestReporter.start","params":{"id":2}}`,
				`{"method":"LifecycleReporter.error","params":{"message":"latest attempt"}}`,
			},
			report: `<testcase name="same" line="2"><failure message="report fallback"/></testcase>`,
			want:   []event.Status{event.StatusSkip, event.StatusFail, event.StatusSkip},
		},
		{
			name: "completed-mixed-statuses",
			actions: []string{
				`{"method":"TestReporter.end","params":{"id":1,"status":"fail"}}`,
				`{"method":"TestReporter.end","params":{"id":3,"status":"pass"}}`,
			},
			report: `<testcase name="same" line="2"/><testcase name="same" line="2"><failure message="different report detail"/></testcase>`,
			want:   []event.Status{event.StatusFail, event.StatusSkip, event.StatusPass},
		},
		{
			name: "active-and-completed",
			actions: []string{
				`{"method":"TestReporter.start","params":{"id":1}}`,
				`{"method":"TestReporter.end","params":{"id":3,"status":"fail"}}`,
			},
			report: `<testcase name="same" line="2"><failure/></testcase><testcase name="same" line="2"/>`,
			want:   []event.Status{event.StatusPass, event.StatusSkip, event.StatusFail},
		},
		{
			name:    "timeout",
			actions: []string{`{"method":"TestReporter.start","params":{"id":3}}`},
			report:  `<testcase name="same" line="2"><failure type="TimeoutError"/></testcase>`,
			want:    []event.Status{event.StatusSkip, event.StatusSkip, event.StatusError},
		},
		{
			name:    "completed-skip-without-start",
			actions: []string{`{"method":"TestReporter.end","params":{"id":2,"status":"skip"}}`},
			report:  `<testcase name="same" line="2"><skipped/></testcase>`,
			want:    []event.Status{event.StatusSkip, event.StatusSkip, event.StatusSkip},
		},
		{
			name:      "no-execution-evidence",
			report:    `<testcase name="same" line="2"/>`,
			want:      []event.Status{event.StatusPending, event.StatusPending, event.StatusPending},
			wantError: true,
		},
		{
			name:      "partially-known-subset",
			actions:   []string{`{"method":"TestReporter.end","params":{"id":1,"status":"pass"}}`},
			report:    `<testcase name="same" line="2"/><testcase name="same" line="2"/>`,
			want:      []event.Status{event.StatusPass, event.StatusPending, event.StatusPending},
			wantError: true,
		},
		{
			name: "executed-case-cannot-be-omitted",
			actions: []string{
				`{"method":"TestReporter.end","params":{"id":1,"status":"pass"}}`,
				`{"method":"TestReporter.start","params":{"id":2}}`,
			},
			report:    `<testcase name="same" line="2"/>`,
			want:      []event.Status{event.StatusPass, event.StatusRunning, event.StatusPending},
			wantError: true,
		},
		{
			name:      "completed-result-cannot-change",
			actions:   []string{`{"method":"TestReporter.end","params":{"id":1,"status":"fail"}}`},
			report:    `<testcase name="same" line="2"/>`,
			want:      []event.Status{event.StatusFail, event.StatusPending, event.StatusPending},
			wantError: true,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			session := engine.New()
			p := newRunParser("/PROJECT", session.Apply)
			enterFile(t, p, "/PROJECT/a.test.ts")
			now := time.Unix(100, 0)
			for id := 1; id <= 3; id++ {
				feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"name":"same","url":"/PROJECT/a.test.ts","line":2}}`, id))
			}
			feed(t, p, now, scenario.actions...)
			before := make(map[string]event.Event)
			for id, result := range p.terminal {
				before[id] = result
			}
			report := `<testsuites><testsuite file="a.test.ts">` + scenario.report + `</testsuite></testsuites>`
			err := p.reconcile([]byte(report))
			if (err != nil) != scenario.wantError {
				t.Fatalf("reconcile error=%v, wantError=%v", err, scenario.wantError)
			}
			for i, status := range scenario.want {
				id := childIdentity("bun:a.test.ts", "test", "same", 2, i+1)
				node := session.Get(id)
				if node == nil || node.Status != status {
					t.Fatalf("focused declaration %d: %+v, want %s", i+1, node, status)
				}
				if previous, ok := before[id]; ok && scenario.name != "active-retry-changes-status" {
					if node.Status != previous.Status || node.DurationMs != previous.DurationMs {
						t.Fatalf("changed completed inspector outcome: previous=%+v node=%+v", previous, node)
					}
				}
			}
			if !scenario.wantError && p.running() {
				t.Fatal("focused reconciliation left a running test")
			}
			if scenario.name == "active-retry-changes-status" {
				node := session.Get("bun:a.test.ts::test:same@2#2")
				if node.Failure == nil || node.Failure.Message != "latest attempt" {
					t.Fatalf("active retry lost its error detail: %+v", node)
				}
			}
			if scenario.name == "lost-second-terminal" {
				if node := session.Get("bun:a.test.ts::test:same@2#2"); node.DurationMs != 125 {
					t.Fatalf("uniquely owned missing terminal lost duration: %+v", node)
				}
			}
		})
	}
}

func TestReconcileFocusedConstrainedAncestryOmissions(t *testing.T) {
	for _, ambiguous := range []bool{false, true} {
		t.Run(fmt.Sprintf("ambiguous=%v", ambiguous), func(t *testing.T) {
			session := engine.New()
			p := newRunParser("/PROJECT", session.Apply)
			enterFile(t, p, "/PROJECT/a.test.ts")
			feed(t, p, time.Unix(100, 0),
				`{"method":"TestReporter.found","params":{"id":1,"name":"(unnamed)","type":"describe","url":"/PROJECT/a.test.ts","line":3}}`,
				`{"method":"TestReporter.found","params":{"id":2,"parentId":1,"name":"same","url":"/PROJECT/a.test.ts","line":8}}`,
				`{"method":"TestReporter.found","params":{"id":3,"name":"same","url":"/PROJECT/a.test.ts","line":8}}`,
				`{"method":"TestReporter.found","params":{"id":4,"parentId":1,"name":"(unnamed)","type":"describe","url":"/PROJECT/a.test.ts","line":4}}`,
				`{"method":"TestReporter.found","params":{"id":5,"parentId":4,"name":"same","url":"/PROJECT/a.test.ts","line":8}}`)
			nested := `<testsuite name="(unnamed)"><testsuite name="(unnamed)"><testcase name="same" line="8"/></testsuite></testsuite>`
			if ambiguous {
				// The completed inner case can own either report path, leaving
				// two possible identities for the other reported declaration.
				feed(t, p, time.Unix(100, 0), `{"method":"TestReporter.end","params":{"id":5,"status":"pass"}}`)
				nested = `<testsuite name="(unnamed)"><testcase name="same" line="8"/></testsuite>`
			} else {
				// The completed root owns the root case; only the deepest live
				// ancestry can own the doubly nested case, despite lost starts.
				feed(t, p, time.Unix(100, 0), `{"method":"TestReporter.end","params":{"id":3,"status":"pass"}}`)
			}
			report := `<testsuites><testsuite file="a.test.ts"><testcase name="same" line="8"/>` + nested + `</testsuite></testsuites>`
			err := p.reconcile([]byte(report))
			if ambiguous {
				if err == nil || !strings.Contains(err.Error(), "unresolved Bun JUnit identity") {
					t.Fatalf("guessed constrained subset: %v", err)
				}
				if summary := session.Summary(); summary.Passed != 1 || summary.Skipped != 0 {
					t.Fatalf("ambiguous subset changed live outcomes: %+v", summary)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			outer := childIdentity("bun:a.test.ts", "suite", "(unnamed)", 3, 1)
			inner := childIdentity(outer, "suite", "(unnamed)", 4, 1)
			for id, status := range map[string]event.Status{
				childIdentity("bun:a.test.ts", "test", "same", 8, 1): event.StatusPass,
				childIdentity(outer, "test", "same", 8, 1):           event.StatusSkip,
				childIdentity(inner, "test", "same", 8, 1):           event.StatusPass,
			} {
				if node := session.Get(id); node == nil || node.Status != status {
					t.Fatalf("lost uniquely constrained identity: %+v, want %s", node, status)
				}
			}
			if summary := session.Summary(); summary.Total != 3 || summary.Passed != 2 || summary.Skipped != 1 {
				t.Fatalf("constrained focused outcomes: %+v", summary)
			}
		})
	}
}

func TestReconcileEntirelyOmittedDeclarations(t *testing.T) {
	for _, executed := range []bool{false, true} {
		t.Run(fmt.Sprintf("executed=%v", executed), func(t *testing.T) {
			session := engine.New()
			p := newRunParser("/PROJECT", session.Apply)
			enterFile(t, p, "/PROJECT/a.test.ts")
			feed(t, p, time.Unix(100, 0),
				`{"method":"TestReporter.found","params":{"id":1,"name":"excluded","url":"/PROJECT/a.test.ts","line":2}}`)
			if executed {
				feed(t, p, time.Unix(100, 0), `{"method":"TestReporter.start","params":{"id":1}}`)
			}
			err := p.reconcile([]byte(`<testsuites/>`))
			if executed {
				if err == nil || !strings.Contains(err.Error(), "omits an executed inspector declaration") {
					t.Fatalf("silently omitted an active declaration: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			want := event.StatusSkip
			if executed {
				want = event.StatusRunning
			}
			if node := session.Get("bun:a.test.ts::test:excluded@2#1"); node == nil || node.Status != want {
				t.Fatalf("entirely omitted declaration: %+v, want %s", node, want)
			}
		})
	}
}

func TestReconcileSharedUnnamedSuiteEvidenceAcrossDeclarationKeys(t *testing.T) {
	for _, distinguishing := range []bool{false, true} {
		t.Run(fmt.Sprintf("distinguishing-sibling=%v", distinguishing), func(t *testing.T) {
			session := engine.New()
			p := newRunParser("/PROJECT", session.Apply)
			enterFile(t, p, "/PROJECT/shared.test.ts")
			now := time.Unix(100, 0)
			feed(t, p, now,
				`{"method":"TestReporter.found","params":{"id":1,"name":"(unnamed)","type":"describe","url":"/PROJECT/shared.test.ts","line":2}}`,
				`{"method":"TestReporter.found","params":{"id":2,"parentId":1,"name":"a","url":"/PROJECT/shared.test.ts","line":8}}`,
				`{"method":"TestReporter.found","params":{"id":3,"name":"(unnamed)","type":"describe","url":"/PROJECT/shared.test.ts","line":3}}`,
				`{"method":"TestReporter.found","params":{"id":4,"parentId":3,"name":"a","url":"/PROJECT/shared.test.ts","line":8}}`)
			extra := ""
			if distinguishing {
				feed(t, p, now,
					`{"method":"TestReporter.found","params":{"id":5,"parentId":1,"name":"b","url":"/PROJECT/shared.test.ts","line":9}}`)
				extra = `<testcase name="b" line="9"/>`
			}
			// Suite line attributes are deliberately not declaration identities:
			// native suites may merge. Only b's shared live parent proves S1.
			report := `<testsuites><testsuite file="shared.test.ts"><testcase name="a" line="8"/><testsuite name="(unnamed)" line="3"><testcase name="a" line="8"><failure message="S1 failure"/></testcase>` + extra + `</testsuite></testsuite></testsuites>`
			err := p.reconcile([]byte(report))
			if !distinguishing {
				if err == nil || !strings.Contains(err.Error(), "ambiguous Bun JUnit outcomes") {
					t.Fatalf("indistinguishable siblings acquired an outcome: %v", err)
				}
				for _, node := range collectNodes(session) {
					if node.Kind == event.KindTest && node.Status != event.StatusPending {
						t.Fatalf("ambiguous sibling was completed: %+v", node)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []struct {
				suiteLine, line int
				name            string
				status          event.Status
			}{
				{2, 8, "a", event.StatusFail},
				{2, 9, "b", event.StatusPass},
				{3, 8, "a", event.StatusPass},
			} {
				parent := childIdentity("bun:shared.test.ts", "suite", "(unnamed)", want.suiteLine, 1)
				id := childIdentity(parent, "test", want.name, want.line, 1)
				node := session.Get(id)
				if node == nil || node.ParentID != parent || node.Status != want.status || node.Location == nil || node.Location.File != "/PROJECT/shared.test.ts" || node.Location.Line != want.line {
					t.Fatalf("shared suite proof changed outcome/source identity: %+v, want %+v", node, want)
				}
				if want.status == event.StatusFail && (node.Failure == nil || node.Failure.Message != "S1 failure") {
					t.Fatalf("shared suite proof lost failure ownership: %+v", node)
				}
			}
		})
	}
}

func TestReconcileOverlappingRootAndUnnamedClassesAtNativeScale(t *testing.T) {
	var rec parserRecorder
	p := newRunParser("/PROJECT", rec.emit)
	enterFile(t, p, "/PROJECT/overlapping.test.ts")
	now := time.Unix(100, 0)
	const count = 20000
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":1,"name":"same","url":"/PROJECT/overlapping.test.ts","line":5}}`)
	for n := range count {
		suiteID, testID := n*2+2, n*2+3
		feed(t, p, now,
			fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"name":"(unnamed)","type":"describe","url":"/PROJECT/overlapping.test.ts","line":2}}`, suiteID),
			fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"same","url":"/PROJECT/overlapping.test.ts","line":5}}`, testID, suiteID))
	}
	var report strings.Builder
	report.WriteString(`<testsuites><testsuite file="overlapping.test.ts"><testcase name="same" line="5" time="0.900"/>`)
	for range count / 2 {
		report.WriteString(`<testcase name="same" line="5" time="0.900"/>`)
	}
	report.WriteString(`<testsuite name="(unnamed)">`)
	for range count / 2 {
		report.WriteString(`<testcase name="same" line="5" time="0.900"/>`)
	}
	report.WriteString(`</testsuite></testsuite></testsuites>`)
	if err := p.reconcile([]byte(report.String())); err != nil {
		t.Fatal(err)
	}
	finished := make(map[string]int, count+1)
	for _, e := range rec.events {
		if e.Type == event.TypeNodeFinished {
			finished[e.NodeID]++
		}
	}
	for n := range count + 1 {
		parent := "bun:overlapping.test.ts"
		if n != 0 {
			parent = childIdentity(parent, "suite", "(unnamed)", 2, n)
		}
		id := childIdentity(parent, "test", "same", 5, 1)
		result, ok := p.terminal[id]
		if !ok || result.Status != event.StatusPass || result.DurationMs != 0 || result.Failure != nil || finished[id] != 1 {
			t.Fatalf("overlapping ancestry outcome for %s: %+v, finishes=%d", id, result, finished[id])
		}
	}
	// Completion does not excuse validating the report's full capacities and
	// status evidence. This report cannot assign its failure to any live pass.
	conflict := strings.Replace(report.String(), `<testcase name="same" line="5" time="0.900"/>`, `<testcase name="same" line="5"><failure message="unowned"/></testcase>`, 1)
	if err := p.reconcile([]byte(conflict)); err == nil || !strings.Contains(err.Error(), "ambiguous Bun JUnit outcomes") {
		t.Fatalf("completed dense partition bypassed report validation: %v", err)
	}
	for id, result := range p.terminal {
		if result.Status != event.StatusPass {
			t.Fatalf("rejected report overwrote completed outcome %s: %+v", id, result)
		}
	}
	if p.running() || p.unresolved() {
		t.Fatal("overlapping ancestry repair left unfinished declarations")
	}
}

func TestReconcileSharedUnnamedSuiteCardinalities(t *testing.T) {
	repeated := make([]int, 32)
	for i := range repeated {
		repeated[i] = 2
	}
	for _, scenario := range []struct {
		name        string
		counts      []int
		root        int
		fail        []bool
		wantError   string
		sameOutcome bool
		bareFailure bool
	}{
		{name: "two-root-pass-one-nested-fail", counts: []int{2, 1}, root: 2, fail: []bool{false, true}, bareFailure: true},
		{name: "three-root-pass-two-nested-fail", counts: []int{3, 2}, root: 3, fail: []bool{false, true}},
		{name: "joint-count-evidence", counts: []int{2, 3, 4}, root: 5, fail: []bool{false, false, true}},
		{name: "equal-counts-remain-ambiguous", counts: []int{2, 2}, root: 2, wantError: "ambiguous Bun JUnit outcomes"},
		{name: "different-subsets-remain-ambiguous", counts: []int{1, 2, 3}, root: 3, wantError: "ambiguous Bun JUnit outcomes"},
		{name: "one-suite-cannot-split-identical-outcomes", counts: []int{2}, root: 1, sameOutcome: true, wantError: "Bun JUnit"},
		{name: "siblings-cannot-split-identical-outcomes", counts: []int{2, 2}, root: 3, sameOutcome: true, wantError: "Bun JUnit"},
		{name: "repeated-classes-cannot-split-identical-outcomes", counts: repeated, root: 31, sameOutcome: true, wantError: "Bun JUnit"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var rec parserRecorder
			session := engine.New()
			p := newRunParser("/PROJECT", func(e event.Event) { rec.emit(e); session.Apply(e) })
			enterFile(t, p, "/PROJECT/counts.test.ts")
			now := time.Unix(100, 0)
			for i := range scenario.counts {
				feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"name":"(unnamed)","type":"describe","url":"/PROJECT/counts.test.ts","line":%d}}`, i+1, i+3))
			}
			nextID := len(scenario.counts) + 1
			total := 0
			for i, count := range scenario.counts {
				for range count {
					feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"same","url":"/PROJECT/counts.test.ts","line":2}}`, nextID, i+1))
					nextID++
					total++
				}
			}
			// The exact confirmed replay retains only this first execution
			// start; neither terminal order nor later starts identify parents.
			feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, len(scenario.counts)+1))
			var report strings.Builder
			report.WriteString(`<testsuites><testsuite file="counts.test.ts">`)
			for range scenario.root {
				report.WriteString(`<testcase name="same" line="2"/>`)
			}
			report.WriteString(`<testsuite name="(unnamed)">`)
			for n := scenario.root; n < total; n++ {
				report.WriteString(`<testcase name="same" line="2">`)
				if !scenario.sameOutcome {
					if scenario.bareFailure {
						report.WriteString(`<failure type="AssertionError"/>`)
					} else {
						report.WriteString(`<failure type="AssertionError" message="nested failure"/>`)
					}
				}
				report.WriteString(`</testcase>`)
			}
			report.WriteString(`</testsuite></testsuite></testsuites>`)
			before := len(rec.events)
			err := p.reconcile([]byte(report.String()))
			if scenario.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), scenario.wantError) {
					t.Fatalf("accepted unproven shared-suite outcomes: %v", err)
				}
				if len(rec.events) != before {
					t.Fatalf("rejected report changed live outcomes: %+v", rec.events[before:])
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for i, count := range scenario.counts {
				parent := childIdentity("bun:counts.test.ts", "suite", "(unnamed)", i+3, 1)
				for occurrence := 1; occurrence <= count; occurrence++ {
					node := session.Get(childIdentity(parent, "test", "same", 2, occurrence))
					want := event.StatusPass
					if scenario.fail[i] {
						want = event.StatusFail
					}
					if node == nil || node.ParentID != parent || node.Status != want || node.Location == nil || node.Location.File != "/PROJECT/counts.test.ts" || node.Location.Line != 2 {
						t.Fatalf("shared suite count lost identity/outcome: %+v, want %s", node, want)
					}
					message := "nested failure"
					if scenario.bareFailure {
						message = "Bun test failed"
					}
					if want == event.StatusFail && (node.Failure == nil || node.Failure.Message != message) {
						t.Fatalf("nested failure detail lost: %+v", node)
					}
				}
			}
			if p.running() || p.unresolved() {
				t.Fatal("shared-suite count repair left unfinished declarations")
			}
		})
	}
}

func TestReconcileSharedSuiteCountsPropagateAcrossKeysAndFocus(t *testing.T) {
	for _, scenario := range []struct {
		name                            string
		omitRootB, startRootB, complete bool
	}{
		{name: "missing-tail"},
		{name: "completed-detail-precedence", complete: true},
		{name: "focused-sibling-omission", omitRootB: true},
		{name: "executed-sibling-cannot-be-omitted", omitRootB: true, startRootB: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var rec parserRecorder
			session := engine.New()
			p := newRunParser("/PROJECT", func(e event.Event) { rec.emit(e); session.Apply(e) })
			enterFile(t, p, "/PROJECT/counts.test.ts")
			now := time.Unix(100, 0)
			feed(t, p, now,
				`{"method":"TestReporter.found","params":{"id":1,"name":"(unnamed)","type":"describe","url":"/PROJECT/counts.test.ts","line":3}}`,
				`{"method":"TestReporter.found","params":{"id":2,"name":"(unnamed)","type":"describe","url":"/PROJECT/counts.test.ts","line":4}}`,
				`{"method":"TestReporter.found","params":{"id":3,"parentId":1,"name":"same","url":"/PROJECT/counts.test.ts","line":2}}`,
				`{"method":"TestReporter.found","params":{"id":4,"parentId":1,"name":"same","url":"/PROJECT/counts.test.ts","line":2}}`,
				`{"method":"TestReporter.found","params":{"id":5,"parentId":2,"name":"same","url":"/PROJECT/counts.test.ts","line":2}}`,
				`{"method":"TestReporter.found","params":{"id":6,"parentId":1,"name":"b","url":"/PROJECT/counts.test.ts","line":8}}`,
				`{"method":"TestReporter.found","params":{"id":7,"parentId":2,"name":"b","url":"/PROJECT/counts.test.ts","line":8}}`,
				`{"method":"TestReporter.start","params":{"id":3}}`)
			if scenario.startRootB {
				feed(t, p, now, `{"method":"TestReporter.start","params":{"id":6}}`)
			}
			var completed event.Event
			if scenario.complete {
				feed(t, p, now,
					`{"method":"TestReporter.start","params":{"id":7}}`,
					`{"method":"LifecycleReporter.error","params":{"message":"original completed detail"}}`)
				feed(t, p, now.Add(125*time.Millisecond), `{"method":"TestReporter.end","params":{"id":7,"status":"fail"}}`)
				completed = p.terminal[p.records[7].stableID]
			}
			rootB := `<testcase name="b" line="8"/>`
			if scenario.omitRootB {
				rootB = ""
			}
			report := `<testsuites><testsuite file="counts.test.ts"><testcase name="same" line="2"/><testcase name="same" line="2"/>` + rootB +
				`<testsuite name="(unnamed)"><testcase name="same" line="2"><failure/></testcase><testcase name="b" line="8" time="0.900"><failure message="report detail"/></testcase></testsuite></testsuite></testsuites>`
			before := len(rec.events)
			err := p.reconcile([]byte(report))
			if scenario.startRootB {
				if err == nil || !strings.Contains(err.Error(), "Bun JUnit") || len(rec.events) != before {
					t.Fatalf("executed sibling omission was not rejected atomically: err=%v events=%+v", err, rec.events[before:])
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, protocolID := range []int{3, 4, 5, 6, 7} {
				record := p.records[protocolID]
				want := event.StatusPass
				if protocolID == 5 || protocolID == 7 {
					want = event.StatusFail
				} else if protocolID == 6 && scenario.omitRootB {
					want = event.StatusSkip
				}
				if node := session.Get(record.stableID); node == nil || node.Status != want {
					t.Fatalf("count evidence did not propagate across declaration keys: %+v, want %s", node, want)
				}
			}
			if scenario.complete && !reflect.DeepEqual(completed, p.terminal[p.records[7].stableID]) {
				t.Fatalf("count inference replaced completed details: before=%+v after=%+v", completed, p.terminal[p.records[7].stableID])
			}
		})
	}
}

func TestReconcileSharedSiblingCapacitiesAtNativeScale(t *testing.T) {
	p := newRunParser("/PROJECT", func(event.Event) {})
	enterFile(t, p, "/PROJECT/counts.test.ts")
	now := time.Unix(100, 0)
	const suites = 10000
	for i := range suites {
		suite := i*3 + 1
		feed(t, p, now,
			fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"name":"(unnamed)","type":"describe","url":"/PROJECT/counts.test.ts","line":3}}`, suite),
			fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"same","url":"/PROJECT/counts.test.ts","line":2}}`, suite+1, suite),
			fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"same","url":"/PROJECT/counts.test.ts","line":2}}`, suite+2, suite))
	}
	var report strings.Builder
	report.WriteString(`<testsuites><testsuite file="counts.test.ts">`)
	for i := range suites * 2 {
		if i == suites {
			report.WriteString(`<testsuite name="(unnamed)">`)
		}
		report.WriteString(`<testcase name="same" line="2" time="0.900"/>`)
	}
	report.WriteString(`</testsuite></testsuite></testsuites>`)
	if err := p.reconcile([]byte(report.String())); err != nil {
		t.Fatal(err)
	}
	for _, record := range p.declarations {
		if record.kind != event.KindTest {
			continue
		}
		result, ok := p.terminal[record.stableID]
		if !ok || result.Status != event.StatusPass || result.Failure != nil || result.DurationMs != 0 {
			t.Fatalf("shared sibling capacities lost a concrete outcome: %s %+v", record.stableID, result)
		}
	}
}

func TestReconcileDeepSharedLineageTargets(t *testing.T) {
	for _, scenario := range []struct {
		name          string
		halfDepth     int
		counts        []int
		nested        int
		nestedFailure bool
		wantError     string
	}{
		{name: "native-equivalent-three-passes", halfDepth: 15, counts: []int{2, 1}, nested: 2},
		{name: "alternate-flow-proves-failure-owners", halfDepth: 15, counts: []int{2, 1}, nested: 2, nestedFailure: true},
		{name: "equal-capacities-remain-ambiguous", halfDepth: 3, counts: []int{2, 2}, nested: 2, nestedFailure: true, wantError: "ambiguous Bun JUnit outcomes"},
		{name: "one-lineage-cannot-split", halfDepth: 3, counts: []int{2}, nested: 1, wantError: "Bun JUnit"},
		{name: "disjoint-lineages-can-differ", halfDepth: 15, counts: []int{1, 1}, nested: 1},
		{name: "disjoint-failure-owners-remain-ambiguous", halfDepth: 3, counts: []int{1, 1}, nested: 1, nestedFailure: true, wantError: "ambiguous Bun JUnit outcomes"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			session := engine.New()
			var rec parserRecorder
			p := newRunParser("/PROJECT", func(e event.Event) { rec.emit(e); session.Apply(e) })
			enterFile(t, p, "/PROJECT/deep-counts.test.ts")
			now := time.Unix(100, 0)
			nextID := 1
			addScopes := func(parent, count int) int {
				for range count {
					feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"(unnamed)","type":"describe","url":"/PROJECT/deep-counts.test.ts","line":3}}`, nextID, parent))
					parent = nextID
					nextID++
				}
				return parent
			}
			outer := addScopes(0, scenario.halfDepth)
			var tests [][]int
			total := 0
			for _, count := range scenario.counts {
				parent := addScopes(outer, scenario.halfDepth)
				var ids []int
				for range count {
					feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"same","url":"/PROJECT/deep-counts.test.ts","line":2}}`, nextID, parent))
					ids = append(ids, nextID)
					nextID++
					total++
				}
				tests = append(tests, ids)
			}
			// The two concrete branches share an interned path, but each
			// branch's siblings must all use the same report target.
			var report strings.Builder
			report.WriteString(`<testsuites><testsuite file="deep-counts.test.ts">`)
			report.WriteString(strings.Repeat(`<testsuite name="(unnamed)">`, scenario.halfDepth))
			for range total - scenario.nested {
				report.WriteString(`<testcase name="same" line="2"/>`)
			}
			report.WriteString(`<testsuite name="(unnamed)">`)
			for range scenario.nested {
				report.WriteString(`<testcase name="same" line="2">`)
				if scenario.nestedFailure {
					report.WriteString(`<failure message="nested assertion"/>`)
				}
				report.WriteString(`</testcase>`)
			}
			report.WriteString(strings.Repeat(`</testsuite>`, scenario.halfDepth+2))
			report.WriteString(`</testsuites>`)
			before := len(rec.events)
			err := p.reconcile([]byte(report.String()))
			if scenario.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), scenario.wantError) {
					t.Fatalf("unproven lineage assignment: %v", err)
				}
				if len(rec.events) != before {
					t.Fatalf("rejected report changed outcomes: %+v", rec.events[before:])
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for branch, ids := range tests {
				want := event.StatusPass
				if scenario.nestedFailure && branch == 0 {
					want = event.StatusFail
				}
				for _, id := range ids {
					record := p.records[id]
					node := session.Get(record.stableID)
					if node == nil || node.Status != want || node.ParentID != p.records[record.found.ParentID].stableID {
						t.Fatalf("coupled report lost concrete owner/outcome: %+v, want %s", node, want)
					}
					if want == event.StatusFail && (node.Failure == nil || node.Failure.Message != "nested assertion") {
						t.Fatalf("coupled report lost failure detail: %+v", node)
					}
				}
			}
			if p.running() || p.unresolved() {
				t.Fatal("coupled report left unfinished declarations")
			}
		})
	}
}

func TestReconcileSharedPrefixContradiction(t *testing.T) {
	for _, scenario := range []struct {
		name           string
		direct, nested int
		ambiguous      bool
	}{
		{name: "thirty-shared-scopes", direct: 15, nested: 17},
		{name: "all-shared-scopes-kept", direct: 30, nested: 32},
		{name: "all-shared-scopes-omitted", direct: 0, nested: 2},
		{name: "equal-paths-remain-ambiguous", direct: 15, nested: 15, ambiguous: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			session := engine.New()
			var rec parserRecorder
			p := newRunParser("/PROJECT", func(e event.Event) { rec.emit(e); session.Apply(e) })
			enterFile(t, p, "/PROJECT/prefix.test.ts")
			now := time.Unix(100, 0)
			addScopes := func(parent, first, count int) int {
				for id := first; id < first+count; id++ {
					feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"(unnamed)","type":"describe","url":"/PROJECT/prefix.test.ts","line":3}}`, id, parent))
					parent = id
				}
				return parent
			}
			outer := addScopes(0, 1, 30)
			inner := addScopes(outer, 31, 2)
			for i, parent := range []int{outer, inner} {
				feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"same","url":"/PROJECT/prefix.test.ts","line":2}}`, 33+i, parent))
			}
			// No inspector terminal is available. Both declarations have the
			// same source identity, but must agree on all thirty shared scopes.
			var report strings.Builder
			report.WriteString(`<testsuites><testsuite file="prefix.test.ts">`)
			for i, depth := range []int{scenario.direct, scenario.nested} {
				report.WriteString(strings.Repeat(`<testsuite name="(unnamed)">`, depth))
				report.WriteString(`<testcase name="same" line="2">`)
				if i == 1 {
					report.WriteString(`<failure message="nested assertion"/>`)
				}
				report.WriteString(`</testcase>`)
				report.WriteString(strings.Repeat(`</testsuite>`, depth))
			}
			report.WriteString(`</testsuite></testsuites>`)
			before := len(rec.events)
			err := p.reconcile([]byte(report.String()))
			if scenario.ambiguous {
				if err == nil || !strings.Contains(err.Error(), "ambiguous Bun JUnit outcomes") {
					t.Fatalf("feasible alternate owners were discarded: %v", err)
				}
				if len(rec.events) != before {
					t.Fatalf("ambiguous report completed declarations: %+v", rec.events[before:])
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for i, status := range []event.Status{event.StatusPass, event.StatusFail} {
				record := p.records[33+i]
				node := session.Get(record.stableID)
				if node == nil || node.Status != status || node.ParentID != p.records[record.found.ParentID].stableID {
					t.Fatalf("shared-prefix proof changed the owning parent: %+v, want %s", node, status)
				}
				if status == event.StatusFail && (node.Failure == nil || node.Failure.Message != "nested assertion") {
					t.Fatalf("shared-prefix proof lost failure detail: %+v", node)
				}
			}
		})
	}
}

func TestJUnitJointPathFeasibility(t *testing.T) {
	scopes := make([]*testRecord, 66)
	for i := range scopes {
		scopes[i] = &testRecord{found: &foundRecord{Name: "(unnamed)"}}
	}
	named := []*testRecord{
		{found: &foundRecord{Name: "outer::\x00"}},
		{found: &foundRecord{Name: "(unnamed)"}},
		{found: &foundRecord{Name: "(unnamed)"}},
		{found: &foundRecord{Name: "tail"}},
	}
	repeatedNamed := []*testRecord{
		{found: &foundRecord{Name: "marker"}},
		{found: &foundRecord{Name: "(unnamed)"}},
		{found: &foundRecord{Name: "marker"}},
		{found: &foundRecord{Name: "(unnamed)"}},
		{found: &foundRecord{Name: "tail"}},
	}
	type requirement struct {
		scopes []*testRecord
		names  []string
	}
	unnamed := func(count int) []string {
		names := make([]string, count)
		for i := range names {
			names[i] = "(unnamed)"
		}
		return names
	}
	for _, scenario := range []struct {
		name         string
		requirements []requirement
		constraints  map[*testRecord]int8
		feasible     bool
	}{
		{
			name: "named-shared-paths",
			requirements: []requirement{
				{named[:3], []string{"outer::\x00", "(unnamed)"}},
				{named, []string{"outer::\x00", "(unnamed)", "tail"}},
			},
			constraints: map[*testRecord]int8{named[1]: 1, named[2]: -1},
			feasible:    true,
		},
		{
			name: "named-shared-path-contradiction",
			requirements: []requirement{
				{named[:3], []string{"outer::\x00", "(unnamed)"}},
				{named, []string{"outer::\x00", "tail"}},
			},
		},
		{
			name: "repeated-named-anchors",
			requirements: []requirement{
				{repeatedNamed[:4], []string{"marker", "(unnamed)", "marker"}},
				{repeatedNamed, []string{"marker", "(unnamed)", "marker", "tail"}},
			},
			feasible: true,
		},
		{
			name: "repeated-named-anchor-contradiction",
			requirements: []requirement{
				{repeatedNamed[:4], []string{"marker", "(unnamed)", "marker"}},
				{repeatedNamed, []string{"marker", "marker", "(unnamed)", "tail"}},
			},
		},
		{
			name: "overlapping-64-scope-blocks",
			requirements: []requirement{
				{scopes[:64], unnamed(32)},
				{scopes[2:], unnamed(30)},
			},
			feasible: true,
		},
		{
			name: "overlapping-block-contradiction",
			requirements: []requirement{
				{scopes[:64], unnamed(35)},
				{scopes[2:], unnamed(30)},
			},
		},
		{
			name: "overlapping-block-known-drop-contradiction",
			requirements: []requirement{
				{scopes[:64], unnamed(32)},
				{scopes[2:], unnamed(30)},
			},
			constraints: map[*testRecord]int8{scopes[0]: -1, scopes[1]: -1},
		},
		{
			name: "disjoint-optional-scopes",
			requirements: []requirement{
				{scopes[:30], unnamed(17)},
				{scopes[30:60], unnamed(15)},
			},
			feasible: true,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			index := newJUnitAncestryIndex()
			var requirements []junitPathRequirement
			for _, r := range scenario.requirements {
				target := 0
				for _, name := range r.names {
					target = index.intern(target, nativeJUnitName(name))
				}
				requirements = append(requirements, junitPathRequirement{
					lineage: junitLineage{scopes: r.scopes},
					target:  target,
				})
			}
			solver := junitCoupling{paths: &junitPathConstraints{index: index}, constraints: scenario.constraints}
			if got := solver.matchRequirements(requirements); got != scenario.feasible {
				t.Fatalf("joint ancestry feasibility=%v, want %v", got, scenario.feasible)
			}
		})
	}
}

func TestReconcileOverlappingNativeScopeWindows(t *testing.T) {
	// Bun 1.3.5: 80 nested scopes, the first 26 explicitly named
	// "(unnamed)" and the rest anonymous, with a test at depths 64..80.
	// All inspector names are identical. The report retains windows of
	// exactly 64 scopes, so successive report paths have lengths 26..10.
	for _, completed := range []int{0, 8, 17} {
		t.Run(fmt.Sprintf("completed=%d", completed), func(t *testing.T) {
			session := engine.New()
			var rec parserRecorder
			p := newRunParser("/PROJECT", func(e event.Event) { rec.emit(e); session.Apply(e) })
			enterFile(t, p, "/PROJECT/windows.test.ts")
			now := time.Unix(100, 0)
			nextID, parent := 1, 0
			var tests []int
			for depth := range 80 {
				feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"(unnamed)","type":"describe","url":"/PROJECT/windows.test.ts","line":3}}`, nextID, parent))
				parent = nextID
				nextID++
				if depth >= 63 {
					feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"at %d","url":"/PROJECT/windows.test.ts","line":3}}`, nextID, parent, depth))
					tests = append(tests, nextID)
					nextID++
				}
			}
			for _, id := range tests[:completed] {
				feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":%d,"status":"pass"}}`, id))
			}
			if completed > 0 && completed < len(tests) {
				feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, tests[completed]))
			}
			var report strings.Builder
			report.WriteString(`<testsuites><testsuite file="windows.test.ts">`)
			report.WriteString(strings.Repeat(`<testsuite name="(unnamed)">`, 26))
			for i := range tests {
				if i > 0 {
					report.WriteString(`</testsuite>`)
				}
				fmt.Fprintf(&report, `<testcase name="at %d" line="3"/>`, 63+i)
			}
			report.WriteString(strings.Repeat(`</testsuite>`, 11))
			report.WriteString(`</testsuites>`)
			before := len(rec.events)
			if err := p.reconcile([]byte(report.String())); err != nil {
				t.Fatal(err)
			}
			for _, id := range tests {
				record := p.records[id]
				node := session.Get(record.stableID)
				if node == nil || node.Status != event.StatusPass || node.ParentID != p.records[record.found.ParentID].stableID {
					t.Fatalf("shifted window lost its concrete test owner: %+v", node)
				}
				if node.Location.File != "/PROJECT/windows.test.ts" || node.Location.Line != 3 {
					t.Fatalf("shifted window changed source identity: %+v", node.Location)
				}
			}
			finished := 0
			for _, e := range rec.events[before:] {
				if e.Type == event.TypeNodeFinished {
					finished++
				}
			}
			if finished != len(tests)-completed {
				t.Fatalf("repaired %d outcomes, want %d missing terminals", finished, len(tests)-completed)
			}
			if p.running() || p.unresolved() {
				t.Fatal("shifted windows left an unfinished inspector record")
			}
		})
	}
}

func equalJUnitScopeWindows(tb testing.TB, kept, omitted int, failure bool, emit func(event.Event)) (*runParser, []byte, []int) {
	tb.Helper()
	p := newRunParser("/PROJECT", emit)
	if err := p.beginFile("/PROJECT/equal-windows.test.ts"); err != nil {
		tb.Fatal(err)
	}
	now := time.Unix(100, 0)
	handle := func(message string) {
		if err := p.handle([]byte(message), now); err != nil {
			tb.Fatal(err)
		}
	}
	nextID, parent := 1, 0
	var tests []int
	for depth := range 127 {
		handle(fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"(unnamed)","type":"describe","url":"/PROJECT/equal-windows.test.ts","line":3}}`, nextID, parent))
		parent = nextID
		nextID++
		if depth >= 63 {
			handle(fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"at %d","url":"/PROJECT/equal-windows.test.ts","line":3}}`, nextID, parent, depth))
			tests = append(tests, nextID)
			nextID++
		}
	}
	var report strings.Builder
	report.WriteString(`<testsuites><testsuite file="equal-windows.test.ts">`)
	report.WriteString(strings.Repeat(`<testsuite name="(unnamed)">`, kept))
	for i := range tests {
		if i == omitted {
			continue
		}
		fmt.Fprintf(&report, `<testcase name="at %d" line="3" time="0.125">`, 63+i)
		if failure && i == 42 {
			report.WriteString(`<failure message="window assertion">window detail</failure>`)
		}
		report.WriteString(`</testcase>`)
	}
	report.WriteString(strings.Repeat(`</testsuite>`, kept+1))
	report.WriteString(`</testsuites>`)
	return p, []byte(report.String()), tests
}

func TestReconcileEqualNativeScopeWindows(t *testing.T) {
	// Repeat a 64-scope pattern with 64-k anonymous scopes followed by k
	// literal "(unnamed)" scopes. Tests at depths 64..127 all report the
	// same k-component path, but each consumes a different native window.
	for _, scenario := range []struct {
		name      string
		kept      int
		completed int
		omitted   int
		failure   bool
	}{
		{name: "all-anonymous", kept: 0, omitted: -1},
		{name: "fourteen-kept", kept: 14, omitted: -1},
		{name: "twenty-kept-failure", kept: 20, omitted: -1, failure: true},
		{name: "thirty-two-kept", kept: 32, omitted: -1},
		{name: "thirty-two-kept-focused-failure", kept: 32, omitted: 17, failure: true},
		{name: "thirty-two-kept-completed", kept: 32, completed: 16, omitted: -1, failure: true},
		{name: "all-named", kept: 64, omitted: -1},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			session := engine.New()
			var rec parserRecorder
			p, report, tests := equalJUnitScopeWindows(t, scenario.kept, scenario.omitted, scenario.failure,
				func(e event.Event) { rec.emit(e); session.Apply(e) })
			now := time.Unix(100, 0)
			for _, id := range tests[:scenario.completed] {
				feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, id))
				feed(t, p, now.Add(25*time.Millisecond), fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":%d,"status":"pass"}}`, id))
			}
			if scenario.completed > 0 {
				feed(t, p, now.Add(time.Second), fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, tests[scenario.completed]))
			}
			before := len(rec.events)
			if err := p.reconcile(report); err != nil {
				t.Fatal(err)
			}
			for i, id := range tests {
				status, duration := event.StatusPass, int64(125)
				if i < scenario.completed {
					duration = 25
				}
				if scenario.failure && i == 42 {
					status = event.StatusFail
				}
				if i == scenario.omitted {
					status, duration = event.StatusSkip, 0
				}
				record := p.records[id]
				node := session.Get(record.stableID)
				if node == nil || node.Status != status || node.DurationMs != duration {
					t.Fatalf("window %d lost its outcome or duration: %+v, want %s/%dms", i, node, status, duration)
				}
				if node.ParentID != p.records[record.found.ParentID].stableID ||
					node.Location.File != "/PROJECT/equal-windows.test.ts" || node.Location.Line != 3 {
					t.Fatalf("window %d changed its concrete identity: %+v", i, node)
				}
				if status == event.StatusFail {
					if node.Failure == nil || node.Failure.Message != "window assertion\nwindow detail" {
						t.Fatalf("window %d lost failure detail: %+v", i, node.Failure)
					}
				} else if node.Failure != nil {
					t.Fatalf("window %d acquired failure detail: %+v", i, node.Failure)
				}
			}
			finished := 0
			for _, e := range rec.events[before:] {
				if e.Type == event.TypeNodeFinished {
					finished++
				}
			}
			if finished != len(tests)-scenario.completed {
				t.Fatalf("repaired %d outcomes, want %d", finished, len(tests)-scenario.completed)
			}
			if p.running() || p.unresolved() {
				t.Fatal("equal windows left unfinished declarations")
			}
		})
	}
}

func BenchmarkReconcileEqualNativeScopeWindows(b *testing.B) {
	for _, kept := range []int{8, 14, 16, 18, 20, 24, 32, 48, 64} {
		b.Run(fmt.Sprintf("kept=%d", kept), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				b.StopTimer()
				p, report, _ := equalJUnitScopeWindows(b, kept, -1, false, func(event.Event) {})
				b.StartTimer()
				if err := p.reconcile(report); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestReconcileNamedScopeWindows(t *testing.T) {
	// Native Bun 1.3.5 retains 64-scope windows with a mandatory marker at
	// depth 47. All report paths have length 35, but their marker positions
	// move left: total cardinalities alone do not constrain these choices.
	for _, completed := range []int{0, 8, 17} {
		t.Run(fmt.Sprintf("completed=%d", completed), func(t *testing.T) {
			session := engine.New()
			var rec parserRecorder
			p := newRunParser("/PROJECT", func(e event.Event) { rec.emit(e); session.Apply(e) })
			enterFile(t, p, "/PROJECT/named-windows.test.ts")
			now := time.Unix(100, 0)
			nextID, parent := 1, 0
			var tests []int
			for depth := range 80 {
				name := "(unnamed)"
				if depth == 47 {
					name = "marker"
				}
				feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":%q,"type":"describe","url":"/PROJECT/named-windows.test.ts","line":2}}`, nextID, parent, name))
				parent = nextID
				nextID++
				if depth >= 63 {
					feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"at %d","url":"/PROJECT/named-windows.test.ts","line":2}}`, nextID, parent, depth))
					tests = append(tests, nextID)
					nextID++
				}
			}
			for _, id := range tests[:completed] {
				feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":%d,"status":"pass"}}`, id))
			}
			if completed > 0 && completed < len(tests) {
				feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, tests[completed]))
			}
			var report strings.Builder
			report.WriteString(`<testsuites><testsuite file="named-windows.test.ts">`)
			for i := range tests {
				report.WriteString(strings.Repeat(`<testsuite name="(unnamed)">`, 26-i))
				report.WriteString(`<testsuite name="marker">`)
				report.WriteString(strings.Repeat(`<testsuite name="(unnamed)">`, 8+i))
				fmt.Fprintf(&report, `<testcase name="at %d" line="2"/>`, 63+i)
				report.WriteString(strings.Repeat(`</testsuite>`, 35))
			}
			report.WriteString(`</testsuite></testsuites>`)
			before := len(rec.events)
			if err := p.reconcile([]byte(report.String())); err != nil {
				t.Fatal(err)
			}
			for _, id := range tests {
				record := p.records[id]
				node := session.Get(record.stableID)
				if node == nil || node.Status != event.StatusPass || node.ParentID != p.records[record.found.ParentID].stableID {
					t.Fatalf("named window changed its concrete owner or outcome: %+v", node)
				}
				if node.Location.File != "/PROJECT/named-windows.test.ts" || node.Location.Line != 2 {
					t.Fatalf("named window changed source identity: %+v", node.Location)
				}
			}
			finished := 0
			for _, e := range rec.events[before:] {
				if e.Type == event.TypeNodeFinished {
					finished++
				}
			}
			if finished != len(tests)-completed {
				t.Fatalf("repaired %d outcomes, want %d missing terminals", finished, len(tests)-completed)
			}
			if p.running() || p.unresolved() {
				t.Fatal("named windows left unfinished declarations")
			}
		})
	}
}

func TestReconcileFocusedOptionalLineageOwners(t *testing.T) {
	for _, scenario := range []struct {
		name          string
		equalCounts   bool
		nestedMarkers int
		rootMarkers   int
		startedY      int
		completedY    int
		wantY         int
		wantError     bool
	}{
		{name: "native-lost-tail", nestedMarkers: 2, rootMarkers: 1, wantY: 9},
		{name: "native-active-selected-owner", nestedMarkers: 2, rootMarkers: 1, startedY: 9, wantY: 9},
		{name: "native-completed-selected-owner", nestedMarkers: 2, rootMarkers: 1, completedY: 9, wantY: 9},
		{name: "opposite-anonymity", nestedMarkers: 1, rootMarkers: 2, wantY: 6},
		{name: "executed-owner-cannot-be-omitted", nestedMarkers: 2, rootMarkers: 1, startedY: 6, wantError: true},
		{name: "equal-marker-counts-remain-ambiguous", equalCounts: true, nestedMarkers: 1, rootMarkers: 1, wantError: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			session := engine.New()
			var rec parserRecorder
			p := newRunParser("/PROJECT", func(e event.Event) { rec.emit(e); session.Apply(e) })
			enterFile(t, p, "/PROJECT/flow.test.ts")
			now := time.Unix(100, 0)
			// Native declarations from the five-line focused fixture. Suites
			// 1 and 2 have identical inspector names but distinct identities.
			for _, found := range []foundRecord{
				{ID: 1, Line: 4, Name: "(unnamed)", Type: "describe"},
				{ID: 2, Line: 5, Name: "(unnamed)", Type: "describe"},
				{ID: 3, Line: 2, Name: "marker", ParentID: 1, Type: "test"},
				{ID: 4, Line: 2, Name: "marker", ParentID: 1, Type: "test"},
				{ID: 5, Line: 3, Name: "S", ParentID: 1, Type: "describe"},
				{ID: 6, Line: 3, Name: "y", ParentID: 5, Type: "test"},
				{ID: 7, Line: 2, Name: "marker", ParentID: 2, Type: "test"},
				{ID: 8, Line: 3, Name: "S", ParentID: 2, Type: "describe"},
				{ID: 9, Line: 3, Name: "y", ParentID: 8, Type: "test"},
			} {
				if scenario.equalCounts && found.ID == 4 {
					continue
				}
				found.URL = "/PROJECT/flow.test.ts"
				params, err := json.Marshal(found)
				if err != nil {
					t.Fatal(err)
				}
				feed(t, p, now, `{"method":"TestReporter.found","params":`+string(params)+`}`)
			}
			// The original lost-tail replay preserves only this start.
			feed(t, p, now, `{"method":"TestReporter.start","params":{"id":3}}`)
			if scenario.startedY != 0 {
				feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, scenario.startedY))
			}
			if scenario.completedY != 0 {
				feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":%d,"status":"pass"}}`, scenario.completedY))
			}
			report := `<testsuites><testsuite file="flow.test.ts"><testsuite name="(unnamed)">` +
				strings.Repeat(`<testcase name="marker" line="2"/>`, scenario.nestedMarkers) +
				`</testsuite>` + strings.Repeat(`<testcase name="marker" line="2"/>`, scenario.rootMarkers) +
				`<testsuite name="S"><testcase name="y" line="3"/></testsuite></testsuite></testsuites>`
			before := len(rec.events)
			err := p.reconcile([]byte(report))
			if scenario.wantError {
				if err == nil || !strings.Contains(err.Error(), "Bun JUnit") {
					t.Fatalf("assigned an unproven focused owner: %v", err)
				}
				if len(rec.events) != before {
					t.Fatalf("rejected focused report changed outcomes: %+v", rec.events[before:])
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range []int{3, 4, 6, 7, 9} {
				record := p.records[id]
				want := event.StatusPass
				if record.found.Name == "y" && id != scenario.wantY {
					want = event.StatusSkip
				}
				node := session.Get(record.stableID)
				if node == nil || node.Status != want || node.ParentID != p.records[record.found.ParentID].stableID {
					t.Fatalf("focused report changed concrete owner %d: %+v, want %s", id, node, want)
				}
			}
			if p.running() || p.unresolved() {
				t.Fatal("focused report left an unfinished inspector record")
			}
		})
	}
}

func TestReconcileCoupledUniqueDuration(t *testing.T) {
	// Native Bun 1.3.5: four same-line tests under a literal "(unnamed)"
	// suite and one under an anonymous suite. Shared ancestry forces all
	// four nested report rows to the former, leaving one unique root row.
	for _, completed := range []int{0, 1, 5} {
		t.Run(fmt.Sprintf("completed=%d", completed), func(t *testing.T) {
			session := engine.New()
			var rec parserRecorder
			p := newRunParser("/PROJECT", func(e event.Event) { rec.emit(e); session.Apply(e) })
			enterFile(t, p, "/PROJECT/duration.test.ts")
			now := time.Unix(100, 0)
			for i := range 2 {
				feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"name":"(unnamed)","type":"describe","url":"/PROJECT/duration.test.ts","line":%d}}`, i+1, i+3))
			}
			for i := range 5 {
				parent := 1
				if i == 4 {
					parent = 2
				}
				feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"same","url":"/PROJECT/duration.test.ts","line":2}}`, i+3, parent))
			}
			for i := range completed {
				start := now.Add(time.Duration(i) * 200 * time.Millisecond)
				feed(t, p, start, fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, i+3))
				feed(t, p, start.Add(time.Duration(25*(i+1))*time.Millisecond), fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":%d,"status":"pass"}}`, i+3))
			}
			if completed < 5 {
				feed(t, p, now.Add(time.Second), fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, completed+3))
			}
			report := `<testsuites><testsuite file="duration.test.ts"><testsuite name="(unnamed)"><testcase name="same" line="2" time="0.008042"/><testcase name="same" line="2" time="0.009007"/><testcase name="same" line="2" time="0.00899"/><testcase name="same" line="2" time="0.009031"/></testsuite><testcase name="same" line="2" time="0.086257"/></testsuite></testsuites>`
			if err := p.reconcile([]byte(report)); err != nil {
				t.Fatal(err)
			}
			for i := range 5 {
				record := p.records[i+3]
				node := session.Get(record.stableID)
				duration := int64(0)
				if i == 4 {
					duration = 86
				}
				if i < completed {
					duration = int64(25 * (i + 1))
				}
				if node == nil || node.Status != event.StatusPass || node.DurationMs != duration {
					t.Fatalf("test %d lost its proved outcome or duration: %+v, want %dms", i, node, duration)
				}
				if node.ParentID != p.records[record.found.ParentID].stableID || node.Location.File != "/PROJECT/duration.test.ts" || node.Location.Line != 2 {
					t.Fatalf("test %d changed its live identity: %+v", i, node)
				}
				finishes := 0
				for _, e := range rec.events {
					if e.Type == event.TypeNodeFinished && e.NodeID == record.stableID {
						finishes++
					}
				}
				if finishes != 1 {
					t.Fatalf("test %d finished %d times", i, finishes)
				}
			}
			if p.running() || p.unresolved() {
				t.Fatal("duration repair left unfinished declarations")
			}
		})
	}
}

func TestJUnitCouplingReusesGloballyFeasibleSiblingChoices(t *testing.T) {
	// Native describe(register) and describe("(unnamed)", register), where
	// register declares uniquely named tests on one source line. Each timing
	// query changes the report target of every sibling on its concrete lineage.
	const count = 4
	p := newRunParser("/PROJECT", func(event.Event) {})
	enterFile(t, p, "/PROJECT/shared.test.ts")
	now := time.Unix(100, 0)
	for branch := range 2 {
		feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"name":"(unnamed)","type":"describe","url":"/PROJECT/shared.test.ts","line":%d}}`, branch+1, branch+5))
	}
	for branch := range 2 {
		for i := range count {
			feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"case %d","url":"/PROJECT/shared.test.ts","line":3}}`, 3+branch*count+i, branch+1, i))
		}
	}
	index := newJUnitAncestryIndex()
	nested := index.intern(0, "(unnamed)")
	solver := junitCoupling{
		parser:      p,
		ancestry:    make(map[*testRecord]junitLineage),
		constraints: make(map[*testRecord]int8),
		targets:     make(map[junitLineageKey]int),
		paths:       &junitPathConstraints{index: index, cache: make(map[junitPathPattern][]int)},
		preserve:    make(map[*testRecord]bool),
		states:      make(map[junitCouplingState]int),
		failed:      make(map[int]bool),
	}
	rootSuite := &reportSuite{file: "/PROJECT/shared.test.ts"}
	nestedSuite := &reportSuite{file: rootSuite.file, name: "(unnamed)", parent: rootSuite, ancestry: nested}
	for i := range count {
		name := fmt.Sprintf("case %d", i)
		records := []*testRecord{p.records[3+i], p.records[3+count+i]}
		for branch, record := range records {
			parent := p.records[branch+1]
			solver.ancestry[record] = junitLineage{root: parent, path: nested, scopes: []*testRecord{parent}}
		}
		solver.groups = append(solver.groups, junitCouplingGroup{
			key: declarationKey{file: rootSuite.file, name: name, line: 3},
			cases: []*reportCase{
				{junitCase: junitCase{Name: name, Line: 3, Time: 0.125}, parent: rootSuite, status: event.StatusPass},
				{junitCase: junitCase{Name: name, Line: 3, Time: 0.250}, parent: nestedSuite, status: event.StatusPass},
			},
			records: records,
		})
	}
	solver.buildMemoTree()
	witness, err := solver.find(nil)
	if err != nil {
		t.Fatal(err)
	}
	solver.remember(witness)
	chosen := make(map[*testRecord]junitOutcomeKey)
	for _, a := range witness {
		a.eachChosen(func(record *testRecord, row junitOutcomeKey) { chosen[record] = row })
	}
	first := p.records[3]
	alternate := junitOutcomeKey{status: event.StatusPass, path: nested}
	if chosen[first].path == nested {
		alternate.path = 0
	}
	if !solver.allows(junitRecordChoice{record: first, row: alternate}) {
		t.Fatal("the other globally coherent lineage orientation was rejected")
	}
	states := len(solver.states)
	for _, group := range solver.groups {
		for _, record := range group.records {
			for _, path := range []int{0, nested} {
				if !solver.allows(junitRecordChoice{record: record, row: junitOutcomeKey{path: path, status: event.StatusPass}}) {
					t.Fatalf("globally witnessed sibling choice was rejected: %s path=%d", record.stableID, path)
				}
			}
		}
	}
	// Two global witnesses certify every choice. Sibling queries must
	// not build new search states or reconstruct the declaration-key flows.
	if len(solver.states) != states {
		t.Fatalf("sibling timing queries repeated global search: states=%d, want %d", len(solver.states), states)
	}
	if solver.allows(junitRecordChoice{record: first, row: junitOutcomeKey{omitted: true}}) ||
		solver.allows(junitRecordChoice{record: first, row: junitOutcomeKey{path: alternate.path, status: event.StatusFail}}) {
		t.Fatal("successful timing witnesses falsely proved another identity or outcome")
	}

	var report strings.Builder
	report.WriteString(`<testsuites><testsuite file="shared.test.ts">`)
	for branch := range 2 {
		if branch == 1 {
			report.WriteString(`<testsuite name="(unnamed)">`)
		}
		for i := range count {
			fmt.Fprintf(&report, `<testcase name="case %d" line="3" time="%s"/>`, i, []string{"0.125", "0.250"}[branch])
		}
	}
	report.WriteString(`</testsuite></testsuite></testsuites>`)
	if err := p.reconcile([]byte(report.String())); err != nil {
		t.Fatal(err)
	}
	for _, group := range solver.groups {
		for _, record := range group.records {
			result, ok := p.terminal[record.stableID]
			if !ok || result.Status != event.StatusPass || result.DurationMs != 0 || result.Failure != nil {
				t.Fatalf("ambiguous sibling timing changed a recoverable outcome: %s %+v", record.stableID, result)
			}
		}
	}
	if p.running() || p.unresolved() {
		t.Fatal("sibling timing recovery left unfinished declarations")
	}

	// Two named-suite markers versus one anonymous marker force one global
	// orientation. Every unique sibling's opposite target has the same proof.
	var markerRecords []*testRecord
	for i, parentID := range []int{1, 1, 2} {
		id := 3 + 2*count + i
		feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"marker","url":"/PROJECT/shared.test.ts","line":2}}`, id, parentID))
		record, parent := p.records[id], p.records[parentID]
		markerRecords = append(markerRecords, record)
		solver.ancestry[record] = junitLineage{root: parent, path: nested, scopes: []*testRecord{parent}}
	}
	solver.groups = append(solver.groups, junitCouplingGroup{
		key: declarationKey{file: rootSuite.file, name: "marker", line: 2},
		cases: []*reportCase{
			{junitCase: junitCase{Name: "marker", Line: 2}, parent: nestedSuite, status: event.StatusPass},
			{junitCase: junitCase{Name: "marker", Line: 2}, parent: nestedSuite, status: event.StatusPass},
			{junitCase: junitCase{Name: "marker", Line: 2}, parent: rootSuite, status: event.StatusPass},
		},
		records: markerRecords,
	})
	solver.nodes, solver.proved, solver.targetProofs = nil, nil, nil
	solver.states, solver.failed = make(map[junitCouplingState]int), make(map[int]bool)
	solver.buildMemoTree()
	witness, err = solver.find(nil)
	if err != nil {
		t.Fatal(err)
	}
	solver.remember(witness)
	for branch, record := range solver.groups[0].records {
		wrongPath := []int{0, nested}[branch]
		if solver.allows(junitRecordChoice{record: record, row: junitOutcomeKey{path: wrongPath, status: event.StatusPass}}) {
			t.Fatal("marker capacities did not force a coherent orientation")
		}
	}
	states = len(solver.states)
	for _, group := range solver.groups {
		for _, record := range group.records {
			wrongPath := 0
			if record.found.ParentID == 2 {
				wrongPath = nested
			}
			if solver.allows(junitRecordChoice{record: record, row: junitOutcomeKey{path: wrongPath, status: event.StatusPass}}) {
				t.Fatal("a sibling escaped the globally impossible concrete target")
			}
		}
	}
	if len(solver.states) != states || len(solver.targetProofs) != 2 {
		t.Fatalf("impossible sibling queries retained distinct search states: states=%d want=%d, target proofs=%d want=2", len(solver.states), states, len(solver.targetProofs))
	}
	if solver.allows(junitRecordChoice{record: first, row: junitOutcomeKey{path: nested, status: event.StatusFail}}) {
		t.Fatal("a feasible lineage falsely proved an impossible leaf outcome")
	}
	states = len(solver.states)
	if solver.allows(junitRecordChoice{record: p.records[4], row: junitOutcomeKey{path: nested, status: event.StatusFail}}) {
		t.Fatal("a second impossible leaf outcome was accepted")
	}
	if len(solver.states) != states {
		t.Fatal("a selected-leaf search retained wide keys beyond its query")
	}
	if possible, known := solver.targetProofs[junitLineageTarget{solver.ancestry[first].key(), nested}]; !known || !possible {
		t.Fatal("a leaf-specific failure was cached as an impossible lineage")
	}
}

func TestReconcileForcedSiblingLineageProofs(t *testing.T) {
	for _, scenario := range []struct {
		name          string
		reversed      bool
		equalMarkers  bool
		omitAnonymous bool
		completed     bool
		sameOutcome   bool
		failureDetail bool
		wantError     string
	}{
		{name: "forced-unique-durations"},
		{name: "opposite-concrete-lineage", reversed: true},
		{name: "forced-omission", omitAnonymous: true},
		{name: "preserve-completed", completed: true},
		{name: "ambiguous-status", equalMarkers: true, wantError: "ambiguous Bun JUnit outcomes"},
		{name: "ambiguous-detail", equalMarkers: true, failureDetail: true, wantError: "ambiguous Bun JUnit failure detail"},
		{name: "ambiguous-omission", equalMarkers: true, omitAnonymous: true, sameOutcome: true, wantError: "report cannot identify omitted declarations"},
		{name: "ambiguous-timing", equalMarkers: true, sameOutcome: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			const count = 4
			session := engine.New()
			p := newRunParser("/PROJECT", session.Apply)
			enterFile(t, p, "/PROJECT/forced.test.ts")
			now := time.Unix(100, 0)
			markers := [2]int{2, 1}
			if scenario.equalMarkers {
				markers[0] = 1
			} else if scenario.reversed {
				markers = [2]int{1, 2}
			}
			next := 3
			var leaves [2][count]int
			for branch := range 2 {
				feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"name":"(unnamed)","type":"describe","url":"/PROJECT/forced.test.ts","line":%d}}`, branch+1, branch+4))
				for i := range count + markers[branch] {
					name, line := "marker", 2
					if i < count {
						name, line = fmt.Sprintf("case %d", i), 3
						leaves[branch][i] = next
					}
					feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":%q,"url":"/PROJECT/forced.test.ts","line":%d}}`, next, branch+1, name, line))
					next++
				}
			}
			namedBranch := 0
			if scenario.reversed {
				namedBranch = 1
			}
			if scenario.completed {
				feed(t, p, now, fmt.Sprintf(`{"method":"TestReporter.start","params":{"id":%d}}`, leaves[namedBranch][0]))
				feed(t, p, now.Add(75*time.Millisecond), fmt.Sprintf(`{"method":"TestReporter.end","params":{"id":%d,"status":"pass"}}`, leaves[namedBranch][0]))
			}
			var report strings.Builder
			report.WriteString(`<testsuites><testsuite file="forced.test.ts">`)
			for path := range 2 {
				if path == 0 {
					report.WriteString(`<testsuite name="(unnamed)">`)
				}
				for i := range count {
					if path == 1 && scenario.omitAnonymous && i == count-1 {
						continue
					}
					fmt.Fprintf(&report, `<testcase name="case %d" line="3" time="%s">`, i, []string{"0.125", "0.250"}[path])
					if scenario.failureDetail || path == 1 && !scenario.sameOutcome {
						fmt.Fprintf(&report, `<failure message="%s assertion"/>`, []string{"named", "anonymous"}[path])
					}
					report.WriteString(`</testcase>`)
				}
				markerCount := 2
				if path == 1 || scenario.equalMarkers {
					markerCount = 1
				}
				report.WriteString(strings.Repeat(`<testcase name="marker" line="2"/>`, markerCount))
				if path == 0 {
					report.WriteString(`</testsuite>`)
				}
			}
			report.WriteString(`</testsuite></testsuites>`)
			err := p.reconcile([]byte(report.String()))
			if scenario.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), scenario.wantError) {
					t.Fatalf("lost real sibling ambiguity: %v, want %q", err, scenario.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for branch, ids := range leaves {
				for i, id := range ids {
					node := session.Get(p.records[id].stableID)
					status, duration := event.StatusPass, int64(125)
					if branch != namedBranch {
						duration = 250
						if !scenario.sameOutcome {
							status = event.StatusFail
						}
						if scenario.omitAnonymous && i == count-1 {
							status, duration = event.StatusSkip, 0
						}
					}
					if scenario.equalMarkers {
						duration = 0
					}
					if scenario.completed && branch == namedBranch && i == 0 {
						duration = 75
					}
					if node == nil || node.Status != status || node.DurationMs != duration {
						t.Fatalf("lineage %d case %d lost its uniquely recoverable outcome: %+v, want %s/%dms", branch, i, node, status, duration)
					}
					if status == event.StatusFail && (node.Failure == nil || node.Failure.Message != "anonymous assertion") {
						t.Fatalf("lineage %d case %d lost failure detail: %+v", branch, i, node.Failure)
					}
				}
			}
			if p.running() || p.unresolved() {
				t.Fatal("sibling reconciliation left unfinished declarations")
			}
		})
	}
}

func independentJUnitPairs(tb testing.TB, pairs int, emit func(event.Event)) (*runParser, []byte) {
	tb.Helper()
	p := newRunParser("/PROJECT", emit)
	if err := p.beginFile("/PROJECT/pairs.test.ts"); err != nil {
		tb.Fatal(err)
	}
	now := time.Unix(100, 0)
	handle := func(message string) {
		if err := p.handle([]byte(message), now); err != nil {
			tb.Fatal(err)
		}
	}
	for pair := range pairs {
		for branch := range 2 {
			parent := pair*6 + branch + 1
			handle(fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"name":"(unnamed)","type":"describe","url":"/PROJECT/pairs.test.ts","line":%d}}`, parent, pair*2+5+branch))
			for child := range 2 {
				id := pair*6 + 3 + branch*2 + child
				handle(fmt.Sprintf(`{"method":"TestReporter.found","params":{"id":%d,"parentId":%d,"name":"pair %d case %d","url":"/PROJECT/pairs.test.ts","line":3}}`, id, parent, pair, child))
			}
		}
	}
	var report strings.Builder
	report.WriteString(`<testsuites><testsuite file="pairs.test.ts">`)
	for path := range 2 {
		if path == 1 {
			report.WriteString(`<testsuite name="(unnamed)">`)
		}
		for pair := range pairs {
			for child := range 2 {
				fmt.Fprintf(&report, `<testcase name="pair %d case %d" line="3" time="%s">`, pair, child, []string{"0.125", "0.250"}[path])
				if child == 1 {
					fmt.Fprintf(&report, `<failure message="pair %d assertion"/>`, pair)
				}
				report.WriteString(`</testcase>`)
			}
		}
	}
	report.WriteString(`</testsuite></testsuite></testsuites>`)
	return p, []byte(report.String())
}

func TestReconcileIndependentAmbiguousSuitePairs(t *testing.T) {
	for _, pairs := range []int{1, 32, 128} {
		t.Run(fmt.Sprint(pairs), func(t *testing.T) {
			session := engine.New()
			p, report := independentJUnitPairs(t, pairs, session.Apply)
			if err := p.reconcile(report); err != nil {
				t.Fatal(err)
			}
			for pair := range pairs {
				for branch := range 2 {
					for child := range 2 {
						record := p.records[pair*6+3+branch*2+child]
						node := session.Get(record.stableID)
						status := event.StatusPass
						if child == 1 {
							status = event.StatusFail
						}
						if node == nil || node.Status != status || node.DurationMs != 0 {
							t.Fatalf("pair %d branch %d case %d lost its outcome or guessed ambiguous timing: %+v", pair, branch, child, node)
						}
						if child == 1 && (node.Failure == nil || node.Failure.Message != fmt.Sprintf("pair %d assertion", pair)) {
							t.Fatalf("pair %d branch %d lost failure detail: %+v", pair, branch, node.Failure)
						}
						if node.ParentID != p.records[record.found.ParentID].stableID || node.Location.File != "/PROJECT/pairs.test.ts" || node.Location.Line != 3 {
							t.Fatalf("pair %d branch %d changed its live identity: %+v", pair, branch, node)
						}
					}
				}
			}
			if p.running() || p.unresolved() {
				t.Fatal("independent suite recovery left unfinished declarations")
			}
		})
	}
	t.Run("global-rejection", func(t *testing.T) {
		var rec parserRecorder
		p, report := independentJUnitPairs(t, 32, rec.emit)
		report = []byte(strings.Replace(string(report),
			`<testcase name="pair 31 case 0" line="3" time="0.125"></testcase>`,
			`<testcase name="pair 31 case 0" line="3" time="0.125"><failure message="unowned assertion"/></testcase>`, 1))
		if err := p.reconcile(report); err == nil || !strings.Contains(err.Error(), "ambiguous Bun JUnit outcomes") {
			t.Fatalf("independent proofs hid an ambiguous outcome: %v", err)
		}
		for _, e := range rec.events {
			if e.Type == event.TypeNodeFinished {
				t.Fatalf("rejected report emitted a partial result: %+v", e)
			}
		}
	})
}

func BenchmarkReconcileIndependentAmbiguousSuitePairs(b *testing.B) {
	for _, pairs := range []int{16, 32, 64, 128, 256} {
		b.Run(fmt.Sprint(pairs), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				b.StopTimer()
				p, report := independentJUnitPairs(b, pairs, func(event.Event) {})
				b.StartTimer()
				if err := p.reconcile(report); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

package playwright

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

func TestDetect(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "tests")
	if err := os.Mkdir(child, 0755); err != nil {
		t.Fatal(err)
	}
	pkg := filepath.Join(root, "package.json")
	if err := os.WriteFile(pkg, []byte(`{"dependencies":{"playwright":"1.56.0"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	a := New()
	if _, ok := a.Detect(child); ok {
		t.Fatal("browser automation library alone is not a test runner")
	}
	if err := os.WriteFile(pkg, []byte(`{"devDependencies":{"@playwright/test":"1.56.0"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if d, ok := a.Detect(child); !ok || d.RootDir != root {
		t.Fatalf("Detect = %+v, %v", d, ok)
	}
	if err := os.WriteFile(filepath.Join(child, "playwright.config.mts"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if d, ok := a.Detect(child); !ok || d.RootDir != child {
		t.Fatalf("nearest config: %+v, %v", d, ok)
	}
}

func TestDiscoverySelectionAndResults(t *testing.T) {
	a := New()
	var events []event.Event
	makeParser := func(discover bool) *parser {
		return &parser{adapter: a, discover: discover, emit: func(e event.Event) { events = append(events, e) }, seen: map[string]bool{}, active: map[string]bool{}}
	}
	p := makeParser(true)
	chromium := report{Type: "discover", ID: "chrome", Path: []string{"chromium", "tests/a.spec.ts", "group", "works"}, Location: event.Location{File: "/project/tests/a.spec.ts", Line: 7, Col: 2}}
	firefox := chromium
	firefox.ID = "firefox"
	firefox.Path = []string{"firefox", "tests/a.spec.ts", "group", "works"}
	p.handle(chromium)
	p.handle(firefox)
	p.handle(report{Type: "result", ID: "chrome", Status: "skipped"})
	if len(events) != 8 {
		t.Fatalf("discovery events: %+v", events)
	}
	leaf := events[3]
	if leaf.NodeID != testID("chrome") || leaf.ParentID != events[2].NodeID || leaf.NodeKind != event.KindTest {
		t.Fatalf("leaf: %+v", leaf)
	}
	if loc, ok := a.Locate(leaf.NodeID); !ok || loc != chromium.Location {
		t.Fatalf("Locate = %+v, %v", loc, ok)
	}
	plan, err := a.selection(adapter.Selection{NodeIDs: []string{events[2].NodeID, leaf.NodeID}})
	if err != nil || !reflect.DeepEqual(plan.lines, []string{"[chromium] › tests/a.spec.ts › group › works"}) {
		t.Fatalf("selection = %v, %v", plan, err)
	}
	if _, err := a.selection(adapter.Selection{NodeIDs: []string{"unknown"}}); err == nil {
		t.Fatal("unknown selection should not run everything")
	}

	events = nil
	p = makeParser(false)
	p.handle(chromium)
	p.handle(firefox)
	p.handle(report{Type: "start", ID: "chrome"})
	p.handle(report{Type: "result", ID: "chrome", Status: "unexpected", Duration: 12, Errors: []reportError{{Message: "Assertion failed", Location: &chromium.Location}}})
	failure := events[len(events)-1]
	if failure.Status != event.StatusFail || failure.Failure == nil || failure.Failure.Message != "Assertion failed" || failure.Failure.Frames[0].Line != 7 {
		t.Fatalf("failure: %+v", failure)
	}
	p.handle(report{Type: "start", ID: "chrome"})
	p.handle(report{Type: "result", ID: "chrome", Status: "flaky", Duration: 25})
	p.handle(report{Type: "result", ID: "firefox", Status: "skipped"})
	passed, skipped := events[len(events)-2], events[len(events)-1]
	if passed.NodeID != leaf.NodeID || passed.Status != event.StatusPass || passed.Failure != nil || passed.DurationMs != 25 || skipped.Status != event.StatusSkip || len(p.failed) != 0 {
		t.Fatalf("final outcomes: %+v, %+v", passed, skipped)
	}
}

func TestReporterFraming(t *testing.T) {
	var events []event.Event
	p := parser{emit: func(e event.Event) { events = append(events, e) }}
	for _, text := range []string{"config log", prefix[:5], prefix[5:] + `{"type":"output","id":"case","stream":"stderr","text":"hello\nworld"}` + "\n", prefix + `{"type":"end","status":"passed"}` + "\n"} {
		if _, err := p.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if p.err != nil || !p.ended || p.status != "passed" || len(events) != 2 || events[1].NodeID != testID("case") || events[1].Text != "hello\nworld" || events[1].Stream != event.StreamStderr {
		t.Fatalf("parsed events: %+v, error: %v", events, p.err)
	}
}

package jest

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
)

func TestPlanRuns(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "first.test.js")
	second := filepath.Join(root, "second.test.js")
	projects := []project{{ID: "a", Name: "alpha", RootDir: root, Args: []string{"--selectProjects", "alpha"}}, {ID: "b", RootDir: root}}
	suite := []string{"group [x]", "inner"}
	ids := []string{
		testNodeID("a", first, suite, "a+b? (ok)"),
		testNodeID("a", first, suite, "a.b|c"),
		testNodeID("a", second, suite, "a+b? (ok)"),
		fileNodeID("b", first),
		testNodeID("b", first, suite, "not a restriction"),
	}
	runs, err := planRuns(projects, adapter.Selection{NodeIDs: ids})
	if err != nil || len(runs) != 3 {
		t.Fatalf("planRuns = %#v, %v", runs, err)
	}
	if got, want := runs[0].namePattern(), `^(?:group \[x\] inner a\+b\? \(ok\)|group \[x\] inner a\.b\|c)(?![\s\S])`; got != want {
		t.Errorf("first pattern = %q, want %q", got, want)
	}
	args := runs[0].args("/embedded reporter.cjs")
	if !slices.Equal(args[:2], projects[0].Args) || !slices.Equal(args[len(args)-3:], []string{"--runTestsByPath", "--", first}) {
		t.Errorf("first args = %q", args)
	}
	if runs[1].file != second || len(runs[1].selectors) != 1 || runs[2].project.ID != "b" || runs[2].namePattern() != "" {
		t.Errorf("incorrect file/project isolation: %#v", runs)
	}
	runs, err = planRuns(projects, adapter.Selection{NodeIDs: []string{projectNodeID("a"), ids[0]}})
	if err != nil || len(runs) != 1 || runs[0].file != "" || len(runs[0].selectors) != 0 {
		t.Errorf("whole project = %#v, %v", runs, err)
	}
	runs, err = planRuns(projects, adapter.Selection{NodeIDs: []string{diagnosticPrefix + fileNodeID("a", first)}})
	if err != nil || len(runs) != 1 || runs[0].file != first || len(runs[0].selectors) != 0 {
		t.Errorf("diagnostic retry = %#v, %v", runs, err)
	}
	runs, err = planRuns(projects, adapter.Selection{NodeIDs: []string{suiteNodeID("a", first, suite)}})
	if err != nil || len(runs) != 1 || runs[0].namePattern() != `^(?:group \[x\] inner [\s\S]*)(?![\s\S])` {
		t.Errorf("suite plan = %#v, %v", runs, err)
	}
	if _, err := planRuns(projects, adapter.Selection{NodeIDs: []string{testNodeID("unknown", first, nil, "test")}}); err == nil {
		t.Fatal("unknown project accepted")
	}
	if runs, err := planRuns(projects, adapter.Selection{}); err != nil || len(runs) != 2 || runs[0].file != "" || runs[1].file != "" {
		t.Errorf("run all = %#v, %v", runs, err)
	}
}

func TestRunParserLiveResultsAndFailure(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "test with spaces.test.js")
	run := invocation{project: project{ID: "a", Name: "alpha", RootDir: root}, file: file}
	a := New()
	s := engine.New()
	var events []event.Event
	p := newRunParser(a, run, func(e event.Event) {
		events = append(events, e)
		s.Apply(e)
	})
	w := newLineWriter(p.line)
	send := func(r report) {
		t.Helper()
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		line := reporterPrefix + string(data) + "\n"
		_, _ = w.Write([]byte(line[:8]))
		_, _ = w.Write([]byte(line[8:]))
	}
	_, _ = w.Write([]byte("ordinary output\n"))
	send(report{Type: "runStart"})
	send(report{Type: "fileStart", File: file})
	caseA := assertion{Title: "fails", Ancestors: []string{"nested", "suite"}}
	id := testNodeID("a", file, caseA.Ancestors, caseA.Title)
	send(report{Type: "caseStart", File: file, Assertion: caseA})
	if n := s.Get(id); n == nil || n.Status != event.StatusRunning {
		t.Fatalf("case start not live: %+v", n)
	}
	caseA.Status = "failed"
	caseA.Duration = 42
	caseA.Location = &struct{ Line, Column int }{8, 3}
	caseA.Messages = []string{"Expected: 1\nReceived: 2\n    at Object.<anonymous> (" + file + ":9:12)\n    at run (" + filepath.Join(root, "node_modules", "runner.js") + ":1:1)"}
	send(report{Type: "caseResult", File: file, Assertion: caseA})
	if n := s.Get(id); n == nil || n.Status != event.StatusFail || n.DurationMs != 42 || n.Failure == nil || n.Failure.Diff == "" || len(n.Failure.Frames) != 1 || n.Failure.Frames[0].File != file || n.Failure.Frames[0].Line != 9 {
		t.Fatalf("live failed result = %+v", n)
	}
	if loc, ok := a.Locate(id); !ok || loc.File != file || loc.Line != 8 || loc.Col != 4 {
		t.Errorf("Locate(%s) = %v, %v", id, loc, ok)
	}
	send(report{Type: "fileResult", File: file, Assertions: []assertion{caseA, {Title: "todo", Status: "todo"}, {Title: "skipped", Status: "pending"}}})
	send(report{Type: "runComplete", Failed: true})
	w.flush()
	if err := p.finish(&exec.ExitError{}); err != nil {
		t.Fatal(err)
	}
	if n := s.Get(testNodeID("a", file, nil, "todo")); n == nil || n.Status != event.StatusSkip {
		t.Errorf("todo result = %+v", n)
	}
	count := 0
	for _, e := range events {
		if e.NodeID == id && e.Type == event.TypeNodeFinished {
			count++
		}
	}
	if count != 1 || events[0].Type != event.TypeOutput || events[0].Text != "ordinary output\n" {
		t.Errorf("expected one failed finish and ordinary output; got %d, %+v", count, events[0])
	}
}

func TestRunParserFilteredPreservesUnselectedResults(t *testing.T) {
	file := filepath.Join(t.TempDir(), "test.js")
	title := "case"
	selected := testNodeID("a", file, nil, title)
	other := testNodeID("a", file, nil, "case suffix")
	id, _ := splitNodeID(selected)
	run := invocation{project: project{ID: "a"}, file: file, selectors: []nodeID{id}}
	var events []event.Event
	p := newRunParser(New(), run, func(e event.Event) { events = append(events, e) })
	p.handle(report{Type: "fileStart", File: file})
	p.handle(report{Type: "fileResult", File: file, Assertions: []assertion{{Title: title, Status: "passed"}, {Title: "case suffix", Status: "pending"}}})
	p.handle(report{Type: "runComplete"})
	if err := p.finish(nil); err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.NodeID == other {
			t.Errorf("unselected test affected: %+v", e)
		}
	}
	p = newRunParser(New(), run, func(event.Event) {})
	p.handle(report{Type: "caseStart", File: file, Assertion: assertion{Title: "CASE"}})
	p.handle(report{Type: "fileResult", File: file, Assertions: []assertion{{Title: title, Status: "passed"}, {Title: "CASE", Status: "passed"}}})
	p.handle(report{Type: "runComplete"})
	if err := p.finish(nil); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("case-insensitive collision error = %v", err)
	}
	p = newRunParser(New(), run, func(event.Event) {})
	p.handle(report{Type: "fileResult", File: file, Assertions: []assertion{{Title: title, Status: "passed"}, {Title: title, Status: "passed"}}})
	p.handle(report{Type: "runComplete"})
	if err := p.finish(nil); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("duplicate name collision error = %v", err)
	}
}

func TestRunParserDiagnosticAndCancellation(t *testing.T) {
	file := filepath.Join(t.TempDir(), "bad.test.js")
	a := New()
	s := engine.New()
	run := invocation{project: project{ID: "a"}, file: file}
	p := newRunParser(a, run, s.Apply)
	p.handle(report{Type: "fileStart", File: file})
	p.clearStarted()
	if n := s.Get(fileNodeID("a", file)); n == nil || n.Status != event.StatusPending {
		t.Fatalf("cancelled file = %+v", n)
	}
	p = newRunParser(a, run, s.Apply)
	p.handle(report{Type: "fileStart", File: file})
	p.handle(report{Type: "fileResult", File: file, Messages: []string{"could not load test suite"}})
	p.handle(report{Type: "runComplete", Failed: true})
	if err := p.finish(&exec.ExitError{}); err != nil {
		t.Fatal(err)
	}
	diagnostic := diagnosticPrefix + fileNodeID("a", file)
	if n := s.Get(diagnostic); n == nil || n.Status != event.StatusError || n.Failure == nil {
		t.Fatalf("file-run diagnostic = %+v", n)
	}
	p = newRunParser(a, run, s.Apply)
	p.handle(report{Type: "fileStart", File: file})
	p.handle(report{Type: "caseStart", File: file, Assertion: assertion{Title: "test"}})
	p.clearStarted()
	if n := s.Get(testNodeID("a", file, nil, "test")); n == nil || n.Status != event.StatusPending {
		t.Fatalf("cancelled case = %+v", n)
	}
	if err := p.finish(nil); err == nil {
		t.Fatal("incomplete reporter stream accepted")
	}
	p = newRunParser(a, run, s.Apply)
	p.handle(report{Type: "fileResult", File: file, Assertions: []assertion{{Title: "test", Status: "passed"}}})
	p.handle(report{Type: "runComplete"})
	if err := p.finish(nil); err != nil {
		t.Fatal(err)
	}
	if n := s.Get(diagnostic); n.Status != event.StatusSkip || n.Failure != nil {
		t.Errorf("old file diagnostic was not cleared: %+v", n)
	}
}

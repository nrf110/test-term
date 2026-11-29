package cargo

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/nrf110/test-term/internal/event"
)

type parseRecorder struct {
	events    []event.Event
	locations map[string]event.Location
}

func (r *parseRecorder) emit(e event.Event) { r.events = append(r.events, e) }

func (r *parseRecorder) locate(id string, loc event.Location) {
	if r.locations == nil {
		r.locations = make(map[string]event.Location)
	}
	r.locations[id] = loc
}

func (r *parseRecorder) finished(id string) event.Event {
	for i := len(r.events) - 1; i >= 0; i-- {
		if e := r.events[i]; e.Type == event.TypeNodeFinished && e.NodeID == id {
			return e
		}
	}
	return event.Event{}
}

func (r *parseRecorder) count(typ event.Type, id string) int {
	var count int
	for _, e := range r.events {
		if e.Type == typ && e.NodeID == id {
			count++
		}
	}
	return count
}

func (r *parseRecorder) stdout(id string) string {
	var b strings.Builder
	for _, e := range r.events {
		if e.Type == event.TypeOutput && e.NodeID == id && e.Stream == event.StreamStdout {
			b.WriteString(e.Text)
		}
	}
	return b.String()
}

func parseTarget() target {
	return target{packageID: "pkg", packageName: "example", kind: "lib", name: "example", packageDir: filepath.Join(string(filepath.Separator), "work", "example")}
}

func parseWorkspaceTarget(t *testing.T) target {
	t.Helper()
	tgt := parseTarget()
	tgt.workspaceRoot = t.TempDir()
	tgt.packageDir = filepath.Join(tgt.workspaceRoot, "example")
	tgt.source = filepath.Join(tgt.packageDir, "src", "lib.rs")
	writeRustSource(t, tgt.source)
	writeRustSource(t, filepath.Join(tgt.workspaceRoot, "src", "lib.rs"))
	writeRustSource(t, filepath.Join(tgt.packageDir, "src", "other.rs"))
	return tgt
}

func parseLines(p *runParser, text string) {
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		p.line(line)
	}
}

func TestLibtestFailureEnrichmentAndOutput(t *testing.T) {
	tgt := parseWorkspaceTarget(t)
	var rec parseRecorder
	p := newRunParser(tgt, rec.emit, rec.locate, map[string]event.Location{"suite::pass": {}, "suite::fail": {}})
	p.line("running 3 tests")
	p.partial("test suite::pass ... ")
	p.partial("test suite::pass ... ")
	p.line("test suite::pass ... ok")
	p.line("test suite::fail ... FAILED")
	id := testID(tgt, "suite::fail")
	if got := rec.finished(id); got.Status != event.StatusFail || got.Failure == nil {
		t.Fatalf("failure did not stream before details: %+v", got)
	}
	if n := rec.count(event.TypeNodeStarted, testID(tgt, "suite::pass")); n != 1 {
		t.Fatalf("pass emitted %d starts", n)
	}
	p.line("test dynamic::new ... ok")
	parseLines(p, `unattributed stdout

failures:

---- suite::fail stdout ----
assertion context
test not_a_result ... ok
test result: ok. 1 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out
failures:
    unexpected_name

thread 'suite::fail' (1234) panicked at example/src/lib.rs:17:9:
assertion failed: expected true
note: run with RUST_BACKTRACE=1

failures:
    suite::fail

test result: FAILED. 2 passed; 1 failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.02s`)
	failed, err := p.finish()
	if !failed || err != nil {
		t.Fatalf("finish = %v, %v", failed, err)
	}
	if got := rec.finished(testID(tgt, "dynamic::new")); got.Status != event.StatusPass || rec.count(event.TypeNodeDiscovered, got.NodeID) != 1 {
		t.Fatalf("dynamic pass not discovered and finished: %+v", got)
	}
	got := rec.finished(id)
	if got.Status != event.StatusFail || got.Failure == nil || !strings.Contains(got.Failure.Message, "test not_a_result ... ok\ntest result: ok.") || !strings.Contains(got.Failure.Message, "failures:\n    unexpected_name") || !strings.Contains(got.Failure.Message, "note: run with RUST_BACKTRACE=1") {
		t.Fatalf("failure detail lost: %+v", got.Failure)
	}
	want := event.Location{File: filepath.Join(tgt.packageDir, "src", "lib.rs"), Line: 17, Col: 9}
	if frames := got.Failure.Frames; len(frames) != 1 || frames[0].File != want.File || frames[0].Line != want.Line || frames[0].Col != want.Col || rec.locations[id] != want {
		t.Fatalf("panic location not resolved: %+v, %v", frames, rec.locations[id])
	}
	if rec.count(event.TypeNodeFinished, id) != 2 || rec.count(event.TypeNodeStarted, id) != 1 {
		t.Fatalf("failure did not enrich the terminal event")
	}
	if !strings.Contains(rec.stdout(id), "test not_a_result ... ok") || !strings.Contains(rec.stdout(tgt.id()), "unattributed stdout") || rec.count(event.TypeNodeDiscovered, testID(tgt, "not_a_result")) != 0 {
		t.Fatalf("stdout wrongly attributed: %+v", rec.events)
	}
}

func TestLibtestFailureBlocksWithEmptyOutput(t *testing.T) {
	tgt := parseWorkspaceTarget(t)
	var rec parseRecorder
	p := newRunParser(tgt, rec.emit, rec.locate, nil)
	parseLines(p, `running 3 tests
test a ... FAILED
test b ... FAILED
test c ... FAILED

failures:

---- a stdout ----
thread 'a' panicked at 'assertion failed', src/other.rs:12:18
context for a

---- c stdout ----
context for c

failures:
    a
    b
    c

test result: FAILED. 0 passed; 3 failed; 0 ignored; 0 measured; 0 filtered out`)
	if failed, err := p.finish(); !failed || err != nil {
		t.Fatalf("finish = %v, %v", failed, err)
	}
	a, b, c := rec.finished(testID(tgt, "a")), rec.finished(testID(tgt, "b")), rec.finished(testID(tgt, "c"))
	if a.Failure == nil || len(a.Failure.Frames) != 1 || a.Failure.Frames[0].File != filepath.Join(tgt.packageDir, "src", "other.rs") || a.Failure.Frames[0].Line != 12 || a.Failure.Frames[0].Col != 18 {
		t.Fatalf("old panic location not resolved: %+v", a.Failure)
	}
	if strings.Contains(a.Failure.Message, "context for c") || b.Failure == nil || b.Failure.Message != "test failed" || c.Failure == nil || c.Failure.Message != "context for c" {
		t.Fatalf("failure blocks not separated: %+v, %+v, %+v", a.Failure, b.Failure, c.Failure)
	}
}

func TestLibtestUnresolvedPanicPathPreservesLocation(t *testing.T) {
	tgt := parseWorkspaceTarget(t)
	loc := event.Location{File: tgt.source, Line: 1}
	id := testID(tgt, "example")
	for _, path := range []string{"unknown.rs", "example/src", filepath.Join(tgt.workspaceRoot, "missing.rs")} {
		t.Run(path, func(t *testing.T) {
			rec := parseRecorder{locations: map[string]event.Location{id: loc}}
			p := newRunParser(tgt, rec.emit, rec.locate, map[string]event.Location{"example": loc})
			panicLine := "thread 'example' panicked at " + path + ":12:3:"
			parseLines(p, `running 1 test
test example ... FAILED

failures:

---- example stdout ----
`+panicLine+`
assertion failed

failures:
    example

test result: FAILED. 0 passed; 1 failed; 0 ignored; 0 measured; 0 filtered out`)
			if failed, err := p.finish(); !failed || err != nil {
				t.Fatalf("finish = %v, %v", failed, err)
			}
			failure := rec.finished(id).Failure
			if failure == nil || len(failure.Frames) != 0 || !strings.Contains(failure.Message, panicLine) {
				t.Fatalf("unresolved panic detail = %+v", failure)
			}
			if got := rec.locations[id]; got != loc {
				t.Fatalf("discovered location overwritten: %+v", got)
			}
			if count := rec.count(event.TypeNodeDiscovered, id); count != 1 {
				t.Fatalf("discovery emitted %d times; want 1", count)
			}
		})
	}
}

func TestLibtestKnownNamesAndIgnoreReasons(t *testing.T) {
	tgt := parseTarget()
	var rec parseRecorder
	known := map[string]event.Location{"alpha": {}, "alpha ... ignored, unusual": {}, "space ... name": {}, "ignored": {}, "plain_skip": {}, "benchmark": {}}
	p := newRunParser(tgt, rec.emit, nil, known)
	p.line("running 5 tests")
	p.partial("test alpha ... ")
	if n := rec.count(event.TypeNodeStarted, testID(tgt, "alpha")); n != 0 {
		t.Fatal("ambiguous partial header started alpha")
	}
	parseLines(p, `test alpha ... ok
test space ... name ... ok
test ignored ... ignored, not available ... ok
test plain_skip ... ignored
test benchmark   ... bench:          1,234 ns/iter (+/- 88)
test result: ok. 2 passed; 0 failed; 2 ignored; 1 measured; 1 filtered out; finished in 0.00s`)
	if failed, err := p.finish(); failed || err != nil {
		t.Fatalf("finish = %v, %v", failed, err)
	}
	for _, name := range []string{"alpha", "space ... name", "benchmark"} {
		if got := rec.finished(testID(tgt, name)); got.Status != event.StatusPass {
			t.Fatalf("%q: %+v", name, got)
		}
	}
	id := testID(tgt, "ignored")
	if got := rec.finished(id); got.Status != event.StatusSkip || got.Failure != nil || !strings.Contains(rec.stdout(id), "not available ... ok") {
		t.Fatalf("ignore reason lost: %+v, %q", got, rec.stdout(id))
	}
	if got := rec.finished(testID(tgt, "plain_skip")); got.Status != event.StatusSkip {
		t.Fatalf("plain ignore: %+v", got)
	}
}

func TestLibtestAmbiguousResultIsOutput(t *testing.T) {
	tgt := parseTarget()
	var rec parseRecorder
	p := newRunParser(tgt, rec.emit, nil, map[string]event.Location{"name": {}, "name ... ignored, reason": {}})
	p.line("running 1 test")
	line := "test name ... ignored, reason ... ok"
	p.line(line)
	p.line("test result: ok. 1 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out")
	if _, err := p.finish(); err == nil {
		t.Fatal("ambiguous result accepted as a complete report")
	}
	if len(p.results) != 0 || !strings.Contains(rec.stdout(tgt.id()), line) {
		t.Fatalf("ambiguous result guessed or lost: %v, %q", p.results, rec.stdout(tgt.id()))
	}
}

func TestLibtestDoctestGroupsAndModeSuffixes(t *testing.T) {
	tgt := parseTarget()
	tgt.kind = "doc"
	var rec parseRecorder
	name := "src/lib.rs - example (line 3)"
	p := newRunParser(tgt, rec.emit, rec.locate, map[string]event.Location{name: {}})
	parseLines(p, `running 1 test
test src/lib.rs - example (line 3) - compile ... ok
test result: ok. 1 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.01s

running 2 tests
test src/lib.rs - example (line 12) - compile fail ... ok
test src/lib.rs - example (line 22) - should panic ... ok
test result: ok. 2 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out`)
	if failed, err := p.finish(); failed || err != nil {
		t.Fatalf("finish = %v, %v", failed, err)
	}
	for _, tc := range []struct {
		name string
		line int
	}{
		{name, 3}, {"src/lib.rs - example (line 12)", 12}, {"src/lib.rs - example (line 22)", 22},
	} {
		id := testID(tgt, tc.name)
		if got, loc := rec.finished(id), rec.locations[id]; got.Status != event.StatusPass || loc.Line != tc.line || loc.File != filepath.Join(tgt.packageDir, "src", "lib.rs") {
			t.Fatalf("doc %q: %+v, %+v", tc.name, got, loc)
		}
	}
}

func TestLibtestMalformedReport(t *testing.T) {
	for _, tc := range []struct {
		name   string
		lines  string
		strict bool
	}{
		{"missing run", "error: build failed", false},
		{"missing summary", "running 1 test\ntest example ... ok", false},
		{"wrong count", "running 2 tests\ntest example ... ok\ntest result: ok. 1 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out", false},
		{"wrong status", "running 1 test\ntest example ... ok\ntest result: FAILED. 1 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out", false},
		{"malformed summary", "running 1 test\ntest example ... ok\ntest result: ok. 1 passed", false},
		{"stale exact selection", "running 0 tests\ntest result: ok. 0 passed; 0 failed; 0 ignored; 0 measured; 1 filtered out", true},
		{"unexpected exact result", "running 1 test\ntest other ... ok\ntest result: ok. 1 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rec parseRecorder
			p := newRunParser(parseTarget(), rec.emit, nil, map[string]event.Location{"example": {}})
			p.strictNames = tc.strict
			parseLines(p, tc.lines)
			if failed, err := p.finish(); failed || err == nil {
				t.Fatalf("finish = %v, %v; expected runner error", failed, err)
			}
		})
	}
}

func TestLibtestUnfinishedPartialClosesWithError(t *testing.T) {
	tgt := parseTarget()
	var rec parseRecorder
	p := newRunParser(tgt, rec.emit, nil, map[string]event.Location{"slow": {}})
	p.line("running 1 test")
	p.partial("test slow ... ")
	id := testID(tgt, "slow")
	if rec.count(event.TypeNodeStarted, id) != 1 {
		t.Fatal("partial header did not start known test")
	}
	if failed, err := p.finish(); failed || err == nil {
		t.Fatalf("finish = %v, %v", failed, err)
	}
	if got := rec.finished(id); got.Status != event.StatusError || got.Failure == nil {
		t.Fatalf("unfinished test left running: %+v", got)
	}
}

func TestLibtestTestIDsEscapeComponents(t *testing.T) {
	tgt := parseTarget()
	seen := make(map[string]bool)
	for _, name := range []string{"a::b", "a%3A%3Ab", "a b", "a+b", "a/b", "a%2Fb"} {
		id := testID(tgt, name)
		if seen[id] {
			t.Fatalf("collision at %q", id)
		}
		seen[id] = true
	}
	other := tgt
	other.kind = "doc"
	if testID(tgt, "a::b") == testID(other, "a::b") {
		t.Fatal("lib and doc test IDs collided")
	}
	other = tgt
	other.packageID += "::lib:x"
	if testID(tgt, "a::b") == testID(other, "a::b") {
		t.Fatal("package test IDs collided")
	}
}

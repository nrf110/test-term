package playwright

import (
	"encoding/json"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/nrf110/test-term/internal/event"
)

func invokeReporter(t *testing.T, script string) []report {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js not on PATH")
	}
	output, err := exec.CommandContext(t.Context(), node, "-e", `
const Reporter = require('./reporter.cjs');
const reporter = new Reporter();
function makeTest(id, status) {
  return {id, expectedStatus: 'passed', results: [], outcome: () => status, titlePath: () => ['', 'project', 'suite.spec.js', id]};
}
function attempt(test, result) {
  test.results.push(result);
  reporter.onTestBegin(test, result);
  reporter.onTestEnd(test, result);
}
`+script).CombinedOutput()
	if err != nil {
		t.Fatalf("invoking reporter: %v\n%s", err, output)
	}
	var reports []report
	for _, line := range strings.Split(strings.TrimSuffix(string(output), "\n"), "\n") {
		payload, ok := strings.CutPrefix(line, prefix)
		if !ok {
			t.Fatalf("unexpected reporter output: %q", line)
		}
		var r report
		if err := json.Unmarshal([]byte(payload), &r); err != nil {
			t.Fatalf("decoding reporter output: %v", err)
		}
		reports = append(reports, r)
	}
	return reports
}

func TestReporterUnexpectedAfterSkippedRetry(t *testing.T) {
	reports := invokeReporter(t, `
const test = makeTest('serial', 'unexpected');
reporter.onBegin({}, {allTests: () => [test]});
attempt(test, {status: 'failed', duration: 15, errors: [{message: 'assertion failed', location: {file: 'suite.spec.js', line: 14, column: 5}}]});
attempt(test, {status: 'skipped', duration: -1, errors: []});
reporter.onEnd({status: 'failed'});
`)
	want := []reportError{{Message: "assertion failed", Location: &event.Location{File: "suite.spec.js", Line: 14, Col: 5}}}
	count := 0
	for _, r := range reports {
		if r.Type != "result" {
			continue
		}
		count++
		if r.Status != "unexpected" || !reflect.DeepEqual(r.Errors, want) {
			t.Errorf("result %d: %+v, errors = %+v, want unexpected with %+v", count, r, r.Errors, want)
		}
	}
	if count != 3 {
		t.Fatalf("got %d results, want 3", count)
	}
}

func TestReporterClampsNegativeDurations(t *testing.T) {
	reports := invokeReporter(t, `
const failed = makeTest('failed', 'unexpected');
const skipped = makeTest('skipped', 'skipped');
reporter.onBegin({}, {allTests: () => [failed, skipped]});
attempt(failed, {status: 'failed', duration: 15, errors: []});
attempt(failed, {status: 'skipped', duration: -1, errors: []});
attempt(skipped, {status: 'skipped', duration: -1, errors: []});
reporter.onEnd({status: 'failed'});
`)
	var durations []int64
	for _, r := range reports {
		if r.Type == "result" {
			durations = append(durations, r.Duration)
		}
	}
	if want := []int64{15, 0, 0, 15, 0}; !reflect.DeepEqual(durations, want) {
		t.Fatalf("durations = %v, want %v", durations, want)
	}
}

func TestReporterIncrementalUTF8Output(t *testing.T) {
	reports := invokeReporter(t, `
const a = makeTest('a', 'expected');
const b = makeTest('b', 'expected');
const bytes = (...values) => Buffer.from(values);
const done = {status: 'passed', duration: 0, errors: []};
reporter.onBegin({}, {allTests: () => [a, b]});
reporter.onTestBegin(a);
reporter.onTestBegin(b);
reporter.onStdOut(bytes(0xf0, 0x9f), a);
reporter.onStdErr(bytes(0xe2), a);
reporter.onStdOut(bytes(0xc3), b);
reporter.onStdOut(bytes(0xe6, 0xb0));
reporter.onStdOut(bytes(0x98, 0x80), a);
reporter.onStdOut(bytes(0xa9), b);
reporter.onStdErr(bytes(0x82, 0xac), a);
reporter.onStdOut(bytes(0xb4));
reporter.onStdOut(bytes(0xe2, 0x82), a);
reporter.onStdOut('text', a);
reporter.onStdErr(bytes(0xe2, 0x82), a);
a.results.push(done);
reporter.onTestEnd(a, done);
reporter.onStdOut(bytes(0xc3), a);
reporter.onTestBegin(a);
reporter.onStdOut(bytes(0xa9), a);
reporter.onStdOut(bytes(0xf0, 0x9f), b);
reporter.onStdErr(bytes(0xc3));
reporter.onEnd({status: 'passed'});
`)
	type outputKey struct {
		id     string
		stream event.Stream
	}
	text := make(map[outputKey]string)
	var aStarts int
	for _, r := range reports {
		switch {
		case r.Type == "output":
			text[outputKey{r.ID, r.Stream}] += r.Text
		case r.Type == "result" && r.ID == "a":
			if got := text[outputKey{"a", "stderr"}]; got != "€�" {
				t.Errorf("stderr at result = %q, want %q", got, "€�")
			}
		case r.Type == "start" && r.ID == "a":
			aStarts++
			if aStarts == 2 {
				if got := text[outputKey{"a", "stdout"}]; got != "😀�text�" {
					t.Errorf("stdout at retry start = %q, want %q", got, "😀�text�")
				}
			}
		case r.Type == "end":
			want := map[outputKey]string{
				{"a", "stdout"}: "😀�text��",
				{"a", "stderr"}: "€�",
				{"b", "stdout"}: "é�",
				{"", "stdout"}:  "水",
				{"", "stderr"}:  "�",
			}
			if !reflect.DeepEqual(text, want) {
				t.Errorf("output at end = %v, want %v", text, want)
			}
		}
	}
	if aStarts != 2 || reports[len(reports)-1].Type != "end" {
		t.Fatal("missing retry start or run end")
	}
}

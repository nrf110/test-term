package cargo

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

func testID(t target, name string) string {
	return t.id() + "::" + url.QueryEscape(name)
}

var (
	runHeader   = regexp.MustCompile(`^running ([0-9]+) tests?(?: \(shuffle seed: [0-9]+\))?$`)
	runSummary  = regexp.MustCompile(`^test result: (ok|FAILED)\. ([0-9]+) passed; ([0-9]+) failed; ([0-9]+) ignored; ([0-9]+) measured; ([0-9]+) filtered out(?:; finished in [0-9]+(?:\.[0-9]+)?s)?$`)
	benchResult = regexp.MustCompile(`^bench: +[0-9,]+(?:\.[0-9]+)? ns/iter \(\+/- [0-9,]+(?:\.[0-9]+)?\)(?: = [0-9,]+ MB/s)?$`)
	panicFrame  = regexp.MustCompile(`^thread .+ panicked at (.+):([0-9]+):([0-9]+):?$`)
)

const resultSeparator = " ... "

// libtest prints result names and ignore reasons without escaping. Prefer names
// from --list, and never split an ambiguous line into a guessed test result.
type result struct {
	name   string
	status event.Status
	reason string
	bench  bool
}

type report struct {
	total          int
	counts         [4]int // passed, failed, ignored, measured
	failures       map[string]bool
	failureSection bool
	failureLines   []string
}

type runParser struct {
	target          target
	emit            adapter.Emit
	locate          func(string, event.Location)
	known           map[string]event.Location
	strictNames     bool
	partialPrefixes map[string]bool
	results         map[string]event.Status
	active          *report
	started         string
	failed          bool
	reports         int
	problem         error
}

func newRunParser(t target, emit adapter.Emit, locate func(id string, loc event.Location), known map[string]event.Location) *runParser {
	p := &runParser{
		target: t, emit: emit, locate: locate, known: known,
		results: make(map[string]event.Status), partialPrefixes: make(map[string]bool),
	}
	for name := range known {
		for i := strings.Index(name, resultSeparator); i >= 0; {
			p.partialPrefixes[name[:i+len(resultSeparator)]] = true
			next := strings.Index(name[i+1:], resultSeparator)
			if next < 0 {
				break
			}
			i += 1 + next
		}
	}
	return p
}

func (p *runParser) fail(format string, args ...any) {
	if p.problem == nil {
		p.problem = fmt.Errorf(format, args...)
	}
}

func (p *runParser) output(id, text string) {
	p.emit(event.Output(id, event.StreamStdout, text+"\n"))
}

// libtest adds descriptions that do not appear in --list, and may pad benchmark
// names on the right. A listed name can itself contain these strings.
func resultNames(display string) [4]string {
	names := [4]string{display}
	name := strings.TrimRight(display, " ")
	if name != display {
		names[1] = name
	}
	for _, mode := range []string{" - should panic", " - compile fail", " - compile"} {
		if base, ok := strings.CutSuffix(name, mode); ok {
			names[2] = base
			if trimmed := strings.TrimRight(base, " "); trimmed != base {
				names[3] = trimmed
			}
			break
		}
	}
	return names
}

func parseStatus(text string) (result, bool) {
	switch text {
	case "ok":
		return result{status: event.StatusPass}, true
	case "FAILED", "FAILED (time limit exceeded)":
		return result{status: event.StatusFail}, true
	case "ignored":
		return result{status: event.StatusSkip}, true
	}
	if reason, ok := strings.CutPrefix(text, "ignored, "); ok {
		return result{status: event.StatusSkip, reason: reason}, true
	}
	if benchResult.MatchString(text) {
		return result{status: event.StatusPass, bench: true}, true
	}
	return result{}, false
}

func (p *runParser) parseResult(text string) (result, bool) {
	body, ok := strings.CutPrefix(text, "test ")
	if !ok {
		return result{}, false
	}
	var known, unknown result
	var nKnown, nUnknown int
	for i := strings.Index(body, resultSeparator); i >= 0; {
		end := i + len(resultSeparator)
		if r, ok := parseStatus(body[end:]); ok && i > 0 {
			names := resultNames(body[:i])
			found := false
			for _, candidate := range names {
				if candidate == "" {
					continue
				}
				if _, exists := p.known[candidate]; exists {
					r.name = candidate
					known = r
					nKnown++
					found = true
				}
			}
			if !found {
				for _, candidate := range names {
					if candidate != "" {
						r.name = candidate
					}
				}
				unknown = r
				nUnknown++
			}
		}
		next := strings.Index(body[i+1:], resultSeparator)
		if next < 0 {
			break
		}
		i += 1 + next
	}
	if nKnown == 1 {
		return known, true
	}
	if nKnown == 0 && nUnknown == 1 && unknown.name != "" {
		return unknown, true
	}
	return result{}, false
}

// partial receives the serial formatter's flushed "test NAME ... " prefix.
// Only known, unambiguous headers can start a test before its result arrives.
func (p *runParser) partial(text string) {
	if p.active == nil || p.active.failureSection || p.started != "" {
		return
	}
	body, ok := strings.CutPrefix(text, "test ")
	if !ok || p.partialPrefixes[body] {
		return
	}
	display, ok := strings.CutSuffix(body, resultSeparator)
	if !ok {
		return
	}
	if _, ok := p.parseResult(text); ok {
		return
	}
	var name string
	for _, candidate := range resultNames(display) {
		if candidate == "" {
			continue
		}
		if _, known := p.known[candidate]; known {
			if name != "" {
				return
			}
			name = candidate
		}
	}
	if name == "" {
		return
	}
	if _, done := p.results[name]; !done {
		p.start(name)
	}
}

func (p *runParser) start(name string) {
	if p.started == name {
		return
	}
	if p.started != "" {
		p.closeUnfinished()
	}
	id := testID(p.target, name)
	loc := p.known[name]
	if loc.File == "" {
		loc = doctestLocation(p.target, name)
		if loc.File != "" && p.locate != nil {
			p.locate(id, loc)
		}
	}
	var location *event.Location
	if loc.File != "" {
		location = &loc
	}
	p.emit(event.NodeDiscovered(id, p.target.id(), name, event.KindTest, location))
	p.emit(event.NodeStarted(id))
	p.started = name
}

func (p *runParser) closeUnfinished() {
	if p.started == "" {
		return
	}
	name := p.started
	p.started = ""
	p.fail("libtest did not finish test %q", name)
	p.emit(event.NodeFinished(testID(p.target, name), event.StatusError, 0, &event.Failure{Message: "libtest did not report a result"}))
}

func (p *runParser) record(r result) {
	p.start(r.name)
	p.started = ""
	p.results[r.name] = r.status
	id := testID(p.target, r.name)
	var failure *event.Failure
	switch {
	case r.bench:
		p.active.counts[3]++
	case r.status == event.StatusPass:
		p.active.counts[0]++
	case r.status == event.StatusFail:
		p.active.counts[1]++
		p.active.failures[r.name] = true
		p.failed = true
		failure = &event.Failure{Message: "test failed"}
	case r.status == event.StatusSkip:
		p.active.counts[2]++
		if r.reason != "" {
			p.output(id, "ignored, "+r.reason)
		}
	}
	p.emit(event.NodeFinished(id, r.status, 0, failure))
}

func (p *runParser) line(text string) {
	text = strings.TrimSuffix(text, "\r")
	if p.active == nil {
		if m := runHeader.FindStringSubmatch(text); m != nil {
			total, err := strconv.Atoi(m[1])
			if err != nil {
				p.fail("invalid libtest run count: %s", text)
			} else {
				p.active = &report{total: total, failures: make(map[string]bool)}
				return
			}
		}
		p.output(p.target.id(), text)
		return
	}
	if m := runSummary.FindStringSubmatch(text); m != nil {
		// Captured stdout can contain lines shaped like a report. The genuine
		// report after failure output is preceded by the final list of names.
		if !p.active.failureSection || p.active.failureList() >= 0 {
			p.summarize(m)
			return
		}
	}
	if p.active.failureSection {
		p.active.failureLines = append(p.active.failureLines, text)
		return
	}
	if text == "failures:" || text == "failures (time limit exceeded):" {
		if len(p.active.failures) != 0 {
			p.active.failureSection = true
			return
		}
	}
	if r, ok := p.parseResult(text); ok {
		_, done := p.results[r.name]
		if _, known := p.known[r.name]; p.strictNames && !known {
			p.fail("libtest reported unexpected test %q", r.name)
		} else if done {
			p.fail("libtest reported test %q more than once", r.name)
		} else {
			p.record(r)
			if r.bench {
				p.output(testID(p.target, r.name), text)
			}
			return
		}
	}
	p.output(p.target.id(), text)
}

func (p *runParser) summarize(m []string) {
	r := p.active
	p.closeUnfinished()
	p.flushFailures()
	var counts [4]int
	var total int
	for i := range counts {
		n, err := strconv.Atoi(m[i+2])
		if err != nil || n > r.total-total {
			p.fail("invalid libtest summary: %s", m[0])
			break
		}
		counts[i] = n
		total += n
	}
	if _, err := strconv.Atoi(m[6]); err != nil {
		p.fail("invalid libtest filtered count: %s", m[0])
	}
	if counts != r.counts || total != r.total || (m[1] == "FAILED") != (counts[1] != 0) {
		p.fail("libtest summary does not match reported results: %s", m[0])
	}
	p.active = nil
	p.reports++
}

// The final failure list is sorted by libtest and uses exact unadorned names.
// Look for it at the tail, not at the first occurrence of "failures:" in output.
func (r *report) failureList() int {
	end := len(r.failureLines)
	for end > 0 && r.failureLines[end-1] == "" {
		end--
	}
	start := end - len(r.failures) - 1
	if start < 0 || (r.failureLines[start] != "failures:" && r.failureLines[start] != "failures (time limit exceeded):") {
		return -1
	}
	seen := make(map[string]bool, len(r.failures))
	for _, line := range r.failureLines[start+1 : end] {
		name, ok := strings.CutPrefix(line, "    ")
		if !ok || !r.failures[name] || seen[name] {
			return -1
		}
		seen[name] = true
	}
	return start
}

func (p *runParser) flushFailures() {
	r := p.active
	if !r.failureSection {
		return
	}
	lines := r.failureLines
	if i := r.failureList(); i >= 0 {
		lines = lines[:i]
	}
	type block struct {
		name  string
		start int
	}
	var blocks []block
	seen := make(map[string]bool, len(r.failures))
	ambiguous := false
	for i, line := range lines {
		if header, ok := strings.CutPrefix(line, "---- "); ok {
			if name, ok := strings.CutSuffix(header, " stdout ----"); ok && r.failures[name] {
				ambiguous = ambiguous || seen[name]
				seen[name] = true
				blocks = append(blocks, block{name, i})
			}
		}
	}
	// A failed test may print another failure header. Repeated headers make
	// block boundaries unknowable, so preserve the text on the target instead.
	if ambiguous || len(blocks) == 0 {
		for _, line := range lines {
			p.output(p.target.id(), line)
		}
		return
	}
	for _, line := range lines[:blocks[0].start] {
		p.output(p.target.id(), line)
	}
	for i, b := range blocks {
		end := len(lines)
		if i+1 < len(blocks) {
			end = blocks[i+1].start
		}
		// The formatter appends a newline to each block and a blank line
		// before the final failure list. Trim only trailing empty lines.
		body := lines[b.start+1 : end]
		for len(body) > 0 && body[len(body)-1] == "" {
			body = body[:len(body)-1]
		}
		id := testID(p.target, b.name)
		failure := &event.Failure{Message: strings.Join(body, "\n")}
		if failure.Message == "" {
			failure.Message = "test failed"
		}
		for _, line := range lines[b.start+1 : end] {
			p.output(id, line)
			if frame, ok := p.frame(line); ok {
				failure.Frames = append(failure.Frames, frame)
			}
		}
		if len(failure.Frames) > 0 && (p.target.kind != "doc" || doctestLocation(p.target, b.name).File == "") {
			f := failure.Frames[0]
			loc := event.Location{File: f.File, Line: f.Line, Col: f.Col}
			if p.locate != nil {
				p.locate(id, loc)
			}
			p.emit(event.NodeDiscovered(id, p.target.id(), b.name, event.KindTest, &loc))
		}
		p.emit(event.NodeFinished(id, event.StatusFail, 0, failure))
	}
}

func (p *runParser) frame(text string) (event.Frame, bool) {
	m := panicFrame.FindStringSubmatch(text)
	if m == nil {
		return event.Frame{}, false
	}
	file := m[1]
	// Older stable Rust includes the panic message on the same line.
	if strings.HasPrefix(file, "'") {
		if i := strings.LastIndex(file, "', "); i >= 0 {
			file = file[i+3:]
		}
	}
	line, lineErr := strconv.Atoi(m[2])
	col, colErr := strconv.Atoi(m[3])
	if file == "" || lineErr != nil || colErr != nil || line <= 0 || col <= 0 {
		return event.Frame{}, false
	}
	file = nativeSourcePath(p.target, file)
	if !regularSourceFile(file) {
		return event.Frame{}, false
	}
	return event.Frame{File: file, Line: line, Col: col}, true
}

func (p *runParser) finish() (failed bool, err error) {
	p.closeUnfinished()
	if p.active != nil {
		p.flushFailures()
		p.active = nil
		p.fail("incomplete libtest report: missing test result summary")
	} else if p.reports == 0 {
		p.fail("no libtest report found")
	}
	if p.strictNames {
		for name := range p.known {
			if _, done := p.results[name]; !done {
				p.fail("libtest did not report selected test %q", name)
			}
		}
	}
	return p.failed, p.problem
}

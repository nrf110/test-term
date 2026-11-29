package jest

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

//go:embed reporter.cjs
var reporterSource []byte

const runtimeID = "jest:runtime"
const diagnosticPrefix = "jest:file-error:"
const reporterPrefix = "\x1eTEST_TERM_JEST\t"

type invocation struct {
	project   project
	file      string
	selectors []nodeID
}

func planRuns(projects []project, sel adapter.Selection) ([]invocation, error) {
	all := len(sel.NodeIDs) == 0 || slices.Contains(sel.NodeIDs, runtimeID)
	byProject := make(map[string][]nodeID)
	known := make(map[string]bool, len(projects))
	for _, p := range projects {
		known[p.ID] = true
	}
	if !all {
		for _, raw := range sel.NodeIDs {
			id, ok := splitNodeID(strings.TrimPrefix(raw, diagnosticPrefix))
			if !ok || !known[id.Project] {
				return nil, fmt.Errorf("unknown Jest node %q", raw)
			}
			byProject[id.Project] = append(byProject[id.Project], id)
		}
	}
	var runs []invocation
	for _, p := range projects {
		ids := byProject[p.ID]
		if all || slices.ContainsFunc(ids, func(id nodeID) bool { return id.File == "" }) {
			runs = append(runs, invocation{project: p})
			continue
		}
		byFile := make(map[string][]nodeID)
		var files []string
		for _, id := range ids {
			if _, ok := byFile[id.File]; !ok {
				files = append(files, id.File)
			}
			byFile[id.File] = append(byFile[id.File], id)
		}
		for _, file := range files {
			ids := byFile[file]
			if slices.ContainsFunc(ids, func(id nodeID) bool { return id.Kind == event.KindFile }) {
				ids = nil
			}
			runs = append(runs, invocation{project: p, file: file, selectors: ids})
		}
	}
	return runs, nil
}

func (r invocation) namePattern() string {
	var patterns []string
	for _, id := range r.selectors {
		name := strings.Join(id.Suites, " ")
		if id.Kind == event.KindTest {
			if len(id.Suites) != 0 {
				name += " "
			}
			name += id.Test
			patterns = append(patterns, regexp.QuoteMeta(name))
		} else {
			patterns = append(patterns, regexp.QuoteMeta(name)+` [\s\S]*`)
		}
	}
	if len(patterns) == 0 {
		return ""
	}
	// The negative lookahead is a true end-of-input anchor in JavaScript,
	// where $ also matches just before a trailing newline.
	return `^(?:` + strings.Join(patterns, "|") + `)(?![\s\S])`
}

func (r invocation) args(reporter string) []string {
	args := append([]string(nil), r.project.Args...)
	args = append(args, "--runInBand", "--watch=false", "--watchAll=false", "--colors=false", "--json=false", "--testLocationInResults", "--reporters="+reporter)
	if pattern := r.namePattern(); pattern != "" {
		args = append(args, "--testNamePattern="+pattern)
	}
	if r.file != "" {
		args = append(args, "--runTestsByPath", "--", r.file)
	}
	return args
}

func (a *Adapter) Run(ctx context.Context, dir string, sel adapter.Selection, emit adapter.Emit) error {
	a.mu.Lock()
	hadRuntime := a.runtime
	a.mu.Unlock()
	if hadRuntime {
		emit(event.NodeFinished(runtimeID, event.StatusSkip, 0, nil))
	}
	projects, err := resolveProjects(ctx, dir)
	if err != nil {
		return a.reportRuntime(ctx, emit, err)
	}
	runs, err := planRuns(projects, sel)
	if err != nil {
		return a.reportRuntime(ctx, emit, err)
	}
	tmp, err := os.MkdirTemp("", "test-term-jest-")
	if err != nil {
		return a.reportRuntime(ctx, emit, err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	reporter := filepath.Join(tmp, "reporter.cjs")
	if err := os.WriteFile(reporter, reporterSource, 0600); err != nil {
		return a.reportRuntime(ctx, emit, err)
	}
	var runErr error
	for _, run := range runs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		args, cleanup, err := materializeJestConfig(run.args(reporter))
		if err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("run Jest project %s: %w", run.project.Name, err))
			continue
		}
		p := newRunParser(a, run, emit)
		stdout := newLineWriter(p.line)
		cmd := jestCommand(ctx, dir, args...)
		var stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = stdout, &stderr
		waitErr := cmd.Run()
		cleanup()
		stdout.flush()
		p.clearStarted()
		if stderr.Len() > 0 {
			emit(event.Output(projectNodeID(run.project.ID), event.StreamStderr, stderr.String()))
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := p.finish(waitErr); err != nil {
			message := strings.TrimSpace(stderr.String())
			if message != "" {
				err = fmt.Errorf("%w\n%s", err, message)
			}
			runErr = errors.Join(runErr, fmt.Errorf("run Jest project %s: %w", run.project.Name, err))
		}
	}
	return a.reportRuntime(ctx, emit, runErr)
}

func (a *Adapter) reportRuntime(ctx context.Context, emit adapter.Emit, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		a.mu.Lock()
		a.runtime = true
		a.mu.Unlock()
		emit(event.NodeDiscovered(runtimeID, "", "Jest runtime", event.KindTest, nil))
		emit(event.NodeFinished(runtimeID, event.StatusError, 0, &event.Failure{Message: err.Error()}))
	}
	return err
}

type lineWriter struct {
	pending []byte
	line    func(string)
}

func newLineWriter(line func(string)) *lineWriter { return &lineWriter{line: line} }

func (w *lineWriter) Write(b []byte) (int, error) {
	n := len(b)
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			w.pending = append(w.pending, b...)
			break
		}
		if len(w.pending) == 0 {
			w.line(string(b[:i+1]))
		} else {
			w.pending = append(w.pending, b[:i+1]...)
			w.line(string(w.pending))
			w.pending = w.pending[:0]
		}
		b = b[i+1:]
	}
	return n, nil
}

func (w *lineWriter) flush() {
	if len(w.pending) != 0 {
		w.line(string(w.pending))
		w.pending = nil
	}
}

type assertion struct {
	Title      string                      `json:"title"`
	Ancestors  []string                    `json:"ancestors"`
	Location   *struct{ Line, Column int } `json:"location"`
	Status     string                      `json:"status"`
	Duration   int64                       `json:"duration"`
	Messages   []string                    `json:"messages"`
	Occurrence int                         `json:"-"`
}

type report struct {
	Type          string                           `json:"type"`
	File          string                           `json:"file"`
	Assertion     assertion                        `json:"assertion"`
	Assertions    []assertion                      `json:"assertions"`
	Messages      []string                         `json:"messages"`
	Console       []struct{ Type, Message string } `json:"console"`
	Duration      int64                            `json:"duration"`
	Failed        bool                             `json:"failed"`
	Interrupted   bool                             `json:"interrupted"`
	SnapshotError string                           `json:"snapshotError"`
}

type runParser struct {
	a                 *Adapter
	run               invocation
	emit              adapter.Emit
	seen              map[string]bool
	active            map[string]bool
	results           map[string]assertion
	failures          map[string]bool
	matched           []bool
	fileFinished      bool
	enumerationFailed bool
	complete          bool
	failed            bool
	snapshotFailed    bool
	interrupted       bool
	err               error
}

func newRunParser(a *Adapter, run invocation, emit adapter.Emit) *runParser {
	return &runParser{a: a, run: run, emit: emit, seen: make(map[string]bool), active: make(map[string]bool), results: make(map[string]assertion), failures: make(map[string]bool), matched: make([]bool, len(run.selectors))}
}

func (p *runParser) line(line string) {
	i := strings.Index(line, reporterPrefix)
	if i < 0 {
		p.emit(event.Output(projectNodeID(p.run.project.ID), event.StreamStdout, line))
		return
	}
	if i > 0 {
		p.emit(event.Output(projectNodeID(p.run.project.ID), event.StreamStdout, line[:i]))
	}
	var r report
	if err := json.Unmarshal([]byte(line[i+len(reporterPrefix):]), &r); err != nil {
		p.err = errors.Join(p.err, fmt.Errorf("invalid Jest reporter record: %w", err))
		return
	}
	p.handle(r)
}

func (p *runParser) handle(r report) {
	switch r.Type {
	case "runStart":
		p.ensureProject()
	case "runComplete":
		p.complete, p.failed, p.interrupted = true, r.Failed, r.Interrupted
		if r.SnapshotError != "" {
			p.snapshotFailed = true
			p.err = errors.Join(p.err, errors.New(r.SnapshotError))
		}
	case "fileStart", "caseStart", "caseResult", "fileResult":
		if !filepath.IsAbs(r.File) || (p.run.file != "" && r.File != p.run.file) {
			p.err = errors.Join(p.err, fmt.Errorf("jest reported unexpected test file %q", r.File))
			return
		}
		fileID := p.ensureFile(r.File)
		switch r.Type {
		case "fileStart":
			if !p.hasChildren(r.File) {
				p.active[fileID] = true
			}
			p.emit(event.NodeStarted(fileID))
		case "caseStart":
			id := p.assertionID(r.File, r.Assertion)
			if _, finished := p.results[id]; p.selected(r.Assertion, false) && !p.active[id] && !finished && !p.knownDuplicate(r.File, r.Assertion) {
				p.ensureTest(r.File, r.Assertion)
				p.active[id] = true
				p.emit(event.NodeStarted(id))
			}
		case "caseResult":
			// Jest's live records lack a duplicate occurrence index. Publish the
			// first provisional result, then reconcile against the full file.
			// For filtered runs, wait until the full file proves the selection.
			if _, finished := p.results[p.assertionID(r.File, r.Assertion)]; len(p.run.selectors) == 0 && !finished && !p.knownDuplicate(r.File, r.Assertion) {
				p.finishCase(r.File, r.Assertion)
			}
		case "fileResult":
			p.fileFinished = true
			p.enumerationFailed = len(r.Messages) != 0 && len(r.Assertions) == 0
			p.finishFileCases(r.File, r.Assertions)
			for _, entry := range r.Console {
				stream := event.StreamStdout
				if entry.Type == "error" || entry.Type == "warn" {
					stream = event.StreamStderr
				}
				p.emit(event.Output(fileID, stream, entry.Message+"\n"))
			}
			p.fileDiagnostic(r.File, r.Messages, r.Duration)
			if p.active[fileID] && !p.hasChildren(r.File) {
				p.emit(event.NodeFinished(fileID, event.StatusSkip, r.Duration, nil))
			}
			delete(p.active, fileID)
		}
	default:
		p.err = errors.Join(p.err, fmt.Errorf("unknown Jest reporter record %q", r.Type))
	}
}

func (p *runParser) assertionID(file string, a assertion) string {
	return testOccurrenceNodeID(p.run.project.ID, file, a.Ancestors, a.Title, a.Occurrence)
}

func (p *runParser) knownDuplicate(file string, a assertion) bool {
	id := testOccurrenceNodeID(p.run.project.ID, file, a.Ancestors, a.Title, 1)
	p.a.mu.Lock()
	_, known := p.a.locs[id]
	p.a.mu.Unlock()
	return known
}

func (p *runParser) finishFileCases(file string, assertions []assertion) {
	// Final results include skipped tests and retries only once. Order equal
	// names by source position, even if Jest ran them in a different order.
	type group struct {
		first   int
		indexes []int
	}
	groups := make(map[string]group, len(assertions))
	for i, a := range assertions {
		id := testNodeID(p.run.project.ID, file, a.Ancestors, a.Title)
		g, exists := groups[id]
		if !exists {
			g.first = i
		} else {
			if len(g.indexes) == 0 {
				g.indexes = append(g.indexes, g.first)
			}
			g.indexes = append(g.indexes, i)
		}
		groups[id] = g
	}
	for _, g := range groups {
		slices.SortStableFunc(g.indexes, func(i, j int) int {
			a, b := assertions[i].Location, assertions[j].Location
			if a == nil || b == nil {
				switch {
				case a == nil && b == nil:
					return 0
				case a == nil:
					return 1
				default:
					return -1
				}
			}
			if order := cmp.Compare(a.Line, b.Line); order != 0 {
				return order
			}
			return cmp.Compare(a.Column, b.Column)
		})
		for occurrence, index := range g.indexes {
			assertions[index].Occurrence = occurrence
		}
	}
	ambiguous := false
	for _, a := range assertions {
		if p.selected(a, true) {
			continue
		}
		// An unselected duplicate is ambiguous even when skipped. For other
		// names, Jest reports tests skipped by the selection as pending.
		if !skippedAssertion(a.Status) || slices.ContainsFunc(p.run.selectors, func(id nodeID) bool { return matchesName(a, id) }) {
			p.ambiguous(file, a)
			ambiguous = true
		}
	}
	if !ambiguous {
		for _, a := range assertions {
			if p.selected(a, false) {
				p.finishCase(file, a)
			}
		}
	}
}

func matchesName(a assertion, id nodeID) bool {
	if len(a.Ancestors) < len(id.Suites) || !slices.Equal(a.Ancestors[:len(id.Suites)], id.Suites) {
		return false
	}
	return id.Kind != event.KindTest || (len(a.Ancestors) == len(id.Suites) && a.Title == id.Test)
}

func (p *runParser) selected(a assertion, recordMatch bool) bool {
	if len(p.run.selectors) == 0 {
		return true
	}
	selected := false
	for i, id := range p.run.selectors {
		if matchesName(a, id) && (id.Kind != event.KindTest || a.Occurrence == id.Occurrence) {
			if recordMatch {
				p.matched[i] = true
			}
			selected = true
		}
	}
	return selected
}

func skippedAssertion(status string) bool {
	switch status {
	case "pending", "skipped", "todo", "disabled":
		return true
	default:
		return false
	}
}

func (p *runParser) ambiguous(file string, a assertion) {
	p.err = errors.Join(p.err, fmt.Errorf("jest name filter is ambiguous in %s (%q); Jest matches flattened names case-insensitively and cannot distinguish duplicate names", file, strings.Join(append(slices.Clone(a.Ancestors), a.Title), " ")))
}

func (p *runParser) ensure(id, parent, name string, kind event.Kind, loc *event.Location) {
	if p.seen[id] && loc == nil {
		return
	}
	if loc != nil {
		if old, ok := p.a.Locate(id); p.seen[id] && ok && old == *loc {
			return
		}
		p.a.remember(id, *loc)
	}
	p.seen[id] = true
	p.emit(event.NodeDiscovered(id, parent, name, kind, loc))
}

func (p *runParser) ensureProject() {
	r := p.run.project
	p.ensure(projectNodeID(r.ID), "", r.Name, event.KindSuite, nil)
}

func (p *runParser) ensureFile(file string) string {
	p.ensureProject()
	project := p.run.project
	id := fileNodeID(project.ID, file)
	p.ensure(id, projectNodeID(project.ID), project.fileName(file), event.KindFile, &event.Location{File: file})
	return id
}

func (p *runParser) ensureTest(file string, a assertion) string {
	parent := p.ensureFile(file)
	delete(p.active, parent)
	p.markChildren(parent)
	project := p.run.project.ID
	for i, title := range a.Ancestors {
		id := suiteNodeID(project, file, a.Ancestors[:i+1])
		p.ensure(id, parent, title, event.KindSuite, &event.Location{File: file})
		parent = id
	}
	id := p.assertionID(file, a)
	var loc *event.Location
	if a.Location != nil {
		loc = &event.Location{File: file, Line: a.Location.Line, Col: a.Location.Column}
	} else if old, ok := p.a.Locate(id); ok {
		loc = &old
	}
	p.ensure(id, parent, a.Title, event.KindTest, loc)
	return id
}

func (p *runParser) finishCase(file string, a assertion) {
	var status event.Status
	switch a.Status {
	case "passed":
		status = event.StatusPass
	case "failed":
		status = event.StatusFail
	case "pending", "skipped", "todo", "disabled":
		status = event.StatusSkip
	default:
		p.err = errors.Join(p.err, fmt.Errorf("unknown Jest assertion status %q", a.Status))
		return
	}
	id := p.ensureTest(file, a)
	delete(p.active, id)
	if previous, ok := p.results[id]; ok && reflect.DeepEqual(previous, a) {
		return
	}
	p.results[id] = a
	p.failures[id] = status.Failing()
	var failure *event.Failure
	if status.Failing() {
		failure = failureFrom(p.run.project.RootDir, file, a.Messages)
	}
	p.emit(event.NodeFinished(id, status, a.Duration, failure))
}

func (p *runParser) fileDiagnostic(file string, messages []string, duration int64) {
	fileID := p.ensureFile(file)
	id := diagnosticPrefix + fileID
	if len(messages) == 0 {
		if _, ok := p.a.Locate(id); ok {
			p.emit(event.NodeFinished(id, event.StatusSkip, 0, nil))
		}
		return
	}
	failure := failureFrom(p.run.project.RootDir, file, messages)
	loc := event.Location{File: file}
	if len(failure.Frames) != 0 {
		frame := failure.Frames[0]
		loc = event.Location{File: frame.File, Line: frame.Line, Col: frame.Col}
	}
	p.ensure(id, fileID, "Jest file error", event.KindTest, &loc)
	p.markChildren(fileID)
	p.failures[id] = true
	p.emit(event.NodeFinished(id, event.StatusError, duration, failure))
}

func (p *runParser) hasChildren(file string) bool {
	p.a.mu.Lock()
	defer p.a.mu.Unlock()
	return p.a.fileChildren[fileNodeID(p.run.project.ID, file)]
}

func (p *runParser) markChildren(fileID string) {
	p.a.mu.Lock()
	defer p.a.mu.Unlock()
	if p.a.fileChildren == nil {
		p.a.fileChildren = make(map[string]bool)
	}
	p.a.fileChildren[fileID] = true
}

func (p *runParser) clearStarted() {
	for id := range p.active {
		p.emit(event.NodeFinished(id, event.StatusPending, 0, nil))
	}
	clear(p.active)
}

func (p *runParser) finish(waitErr error) error {
	if !p.complete {
		return errors.Join(p.err, waitErr, errors.New("jest did not complete its reporter stream"))
	}
	if p.interrupted {
		return errors.Join(p.err, errors.New("jest interrupted the run"))
	}
	if p.run.file != "" && !p.fileFinished {
		return errors.Join(p.err, waitErr, fmt.Errorf("jest did not run selected file %s", p.run.file))
	}
	failed := p.snapshotFailed
	for _, value := range p.failures {
		failed = failed || value
	}
	if !p.enumerationFailed {
		for i, matched := range p.matched {
			if !matched {
				p.err = errors.Join(p.err, fmt.Errorf("jest did not find selected test or suite in %s: %v", p.run.file, p.run.selectors[i]))
			}
		}
	}
	if waitErr != nil {
		var exit *exec.ExitError
		if !errors.As(waitErr, &exit) || !failed {
			return errors.Join(p.err, waitErr)
		}
	}
	if p.failed && !failed {
		return errors.Join(p.err, errors.New("jest reported a run failure without a failed test or file result"))
	}
	return p.err
}

var ansiPattern = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
var stackPattern = regexp.MustCompile(`(?m)^\s*at\s+(?:(.*?)\s+\()?([^()\r\n]+?):(\d+):(\d+)\)?[ \t]*$`)

func failureFrom(root, file string, messages []string) *event.Failure {
	message := strings.TrimSpace(ansiPattern.ReplaceAllString(strings.Join(messages, "\n"), ""))
	if message == "" {
		message = "Jest test failed"
	}
	f := &event.Failure{Message: message}
	for _, m := range stackPattern.FindAllStringSubmatch(message, -1) {
		path := strings.TrimSpace(m[2])
		if strings.HasPrefix(path, "file://") {
			if u, err := url.Parse(path); err == nil {
				path = u.Path
			}
		}
		if strings.HasPrefix(path, "node:") || strings.Contains(filepath.ToSlash(path), "node_modules/") {
			continue
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		line, _ := strconv.Atoi(m[3])
		col, _ := strconv.Atoi(m[4])
		f.Frames = append(f.Frames, event.Frame{Function: m[1], File: path, Line: line, Col: col})
	}
	if len(f.Frames) == 0 {
		f.Frames = []event.Frame{{File: file}}
	}
	var diff []string
	for _, line := range strings.Split(message, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "+ ") || strings.HasPrefix(line, "Expected:") || strings.HasPrefix(line, "Received:") {
			diff = append(diff, line)
		}
	}
	f.Diff = strings.Join(diff, "\n")
	return f
}

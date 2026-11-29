package playwright

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

type reportError struct {
	Message  string
	Location *event.Location
}

type report struct {
	Type, ID, Status, Text string
	Stream                 event.Stream
	Path                   []string
	Location               event.Location
	Repeat                 int
	Duration               int64
	Errors                 []reportError
}

type parser struct {
	adapter      *Adapter
	emit         adapter.Emit
	discover     bool
	selection    *selectionPlan
	matched      map[string]bool
	seen, active map[string]bool
	began, ended bool
	failed       map[string]bool
	pending      []byte
	noise        bytes.Buffer
	status       string
	err          error
}

func (p *parser) Write(data []byte) (int, error) {
	p.pending = append(p.pending, data...)
	for {
		i := bytes.IndexByte(p.pending, '\n')
		if i < 0 {
			break
		}
		p.line(string(p.pending[:i]))
		p.pending = p.pending[i+1:]
	}
	return len(data), nil
}

func (p *parser) line(line string) {
	noise, payload, found := strings.Cut(line, prefix)
	if noise != "" {
		p.noise.WriteString(noise + "\n")
		p.emit(event.Output("", event.StreamStdout, noise+"\n"))
	}
	if !found {
		return
	}
	var r report
	if err := json.Unmarshal([]byte(payload), &r); err != nil {
		p.err = errors.Join(p.err, err)
		return
	}
	p.handle(r)
}

func testID(id string) string { return "playwright:test:" + id }

func containerID(path []string) string {
	encoded, _ := json.Marshal(path)
	return "playwright:group:" + string(encoded)
}

func (p *parser) handle(r report) {
	id := testID(r.ID)
	switch r.Type {
	case "discover":
		if len(r.Path) < 3 || r.ID == "" {
			p.err = errors.Join(p.err, errors.New("invalid Playwright test identity"))
			return
		}
		if p.selection != nil {
			if _, ok := p.selection.ids[id]; ok {
				p.matched[id] = true
			}
			if p.discover {
				if !p.selection.paths[containerID(r.Path)] {
					p.err = errors.Join(p.err, fmt.Errorf("ambiguous Playwright selection also matches %q", r.Path))
				}
				return
			}
		}
		parent := ""
		for i, name := range r.Path[:len(r.Path)-1] {
			group := containerID(r.Path[:i+1])
			kind := event.KindSuite
			var loc *event.Location
			if i == 0 && name == "" {
				name = "Playwright"
			}
			if i == 1 {
				kind = event.KindFile
				pos := event.Location{File: r.Location.File}
				loc = &pos
			}
			p.ensure(group, parent, name, kind, loc, nil)
			parent = group
		}
		name := r.Path[len(r.Path)-1]
		if r.Repeat > 0 {
			name += fmt.Sprintf(" (repeat %d)", r.Repeat+1)
		}
		p.ensure(id, parent, name, event.KindTest, &r.Location, r.Path)
	case "begin":
		p.began = true
	case "start":
		if !p.discover && p.seen[id] {
			p.active[id] = true
			p.emit(event.NodeStarted(id))
		}
	case "result":
		if p.discover || !p.seen[id] {
			return
		}
		delete(p.active, id)
		status := event.StatusError
		var failure *event.Failure
		switch r.Status {
		case "expected", "flaky":
			status = event.StatusPass
		case "skipped":
			status = event.StatusSkip
		case "unexpected":
			status = event.StatusFail
		}
		if status.Failing() {
			failure = failureFrom(r.Errors)
			if failure.Message == "" {
				failure.Message = "Playwright test outcome: " + r.Status
			}
		}
		if p.failed == nil {
			p.failed = make(map[string]bool)
		}
		if status.Failing() {
			p.failed[id] = true
		} else {
			delete(p.failed, id)
		}
		p.emit(event.NodeFinished(id, status, r.Duration, failure))
	case "output":
		if r.ID == "" {
			id = ""
		}
		p.emit(event.Output(id, r.Stream, r.Text))
	case "error":
		p.err = errors.Join(p.err, errors.New(failureFrom(r.Errors).Message))
	case "end":
		p.ended, p.status = true, r.Status
	}
}

func (p *parser) validateSelection() error {
	if p.selection == nil {
		return nil
	}
	var missing []string
	for id, line := range p.selection.ids {
		if !p.matched[id] {
			missing = append(missing, fmt.Sprintf("%s (%s)", line, id))
		}
	}
	if len(missing) == 0 {
		return nil
	}
	sort.Strings(missing)
	return fmt.Errorf("selected Playwright tests not found: %s", strings.Join(missing, ", "))
}

func (p *parser) ensure(id, parent, name string, kind event.Kind, loc *event.Location, path []string) {
	if p.seen[id] {
		return
	}
	p.seen[id] = true
	n := node{parent: parent, path: path}
	if loc != nil {
		n.location = *loc
	}
	p.adapter.mu.Lock()
	p.adapter.nodes[id] = n
	p.adapter.mu.Unlock()
	p.emit(event.NodeDiscovered(id, parent, name, kind, loc))
}

var ansiPattern = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)

func failureFrom(errs []reportError) *event.Failure {
	f := &event.Failure{}
	var messages []string
	for _, e := range errs {
		if e.Message != "" {
			messages = append(messages, ansiPattern.ReplaceAllString(e.Message, ""))
		}
		if e.Location != nil && e.Location.File != "" {
			loc := e.Location
			f.Frames = append(f.Frames, event.Frame{File: filepath.Clean(loc.File), Line: loc.Line, Col: loc.Col})
		}
	}
	f.Message = strings.Join(messages, "\n\n")
	return f
}

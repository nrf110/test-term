package bun

import (
	"encoding/xml"
	"fmt"
	"math"
	"path/filepath"
	"strings"

	"github.com/nrf110/test-term/internal/event"
)

type junitSuite struct {
	Name   string       `xml:"name,attr"`
	File   string       `xml:"file,attr"`
	Line   int          `xml:"line,attr"`
	Suites []junitSuite `xml:"testsuite"`
	Cases  []junitCase  `xml:"testcase"`
}
type junitCase struct {
	Name    string        `xml:"name,attr"`
	File    string        `xml:"file,attr"`
	Line    int           `xml:"line,attr"`
	Time    float64       `xml:"time,attr"`
	Failure *junitFailure `xml:"failure"`
	Error   *junitFailure `xml:"error"`
	Skipped *struct{}     `xml:"skipped"`
}
type junitFailure struct {
	Type    string `xml:"type,attr"`
	Message string `xml:"message,attr"`
	Text    string `xml:",chardata"`
}
type declarationKey struct {
	parent, kind, name string
	line               int
}

type reportSuite struct {
	suite  junitSuite
	parent *reportSuite
	file   string
	fileID string
	path   string
	id     string
}
type reportCase struct {
	junitCase
	parent   *reportSuite
	status   event.Status
	record   *testRecord
	preserve bool
}

// Bun can lose trailing inspector messages and merge same-named JUnit suites.
// Match declarations by owning file, suite names and source line, not XML parent
// identities. XML completion order must never renumber completed duplicate cases.
func (p *runParser) reconcile(data []byte) error {
	var report struct {
		XMLName xml.Name     `xml:"testsuites"`
		Suites  []junitSuite `xml:"testsuite"`
	}
	if err := xml.Unmarshal(data, &report); err != nil {
		return err
	}
	var cases []*reportCase
	var suites []*reportSuite
	var walk func(junitSuite, *reportSuite) error
	walk = func(suite junitSuite, parent *reportSuite) error {
		file := suite.File
		if file == "" {
			if parent == nil {
				file = suite.Name
			} else {
				file = parent.file
			}
		}
		// JUnit attributes are filesystem paths, not inspector file URLs.
		if !filepath.IsAbs(file) {
			file = filepath.Join(p.root, file)
		}
		fileID, abs, err := fileIdentity(p.root, file)
		if err != nil {
			return err
		}
		node := &reportSuite{suite: suite, parent: parent, file: abs, fileID: fileID}
		if parent != nil {
			node.path = parent.path + "\x00" + suite.Name
			suites = append(suites, node)
		}
		for _, c := range suite.Cases {
			if c.Time < 0 || math.IsNaN(c.Time) || math.IsInf(c.Time, 0) {
				return fmt.Errorf("invalid duration for Bun test %q", c.Name)
			}
			cases = append(cases, &reportCase{junitCase: c, parent: node, status: c.status()})
		}
		for _, child := range suite.Suites {
			if err := walk(child, node); err != nil {
				return err
			}
		}
		return nil
	}
	for _, suite := range report.Suites {
		if err := walk(suite, nil); err != nil {
			return err
		}
	}

	// Top-level helper declarations have a source but no inspector entrypoint.
	// Assign their root ownership before resolving any queued transitions, so
	// duplicate occurrences still follow declaration order rather than XML order.
	type lineage struct {
		root *testRecord
		path string
	}
	ancestry := map[*testRecord]lineage{}
	declarations := map[declarationKey][]*testRecord{}
	for _, record := range p.declarations {
		root, path := p.declarationAncestry(record)
		if root == nil {
			continue
		}
		ancestry[record] = lineage{root, path}
		key := declarationKey{path, string(record.kind), *record.found.Name, record.found.Line}
		declarations[key] = append(declarations[key], record)
	}
	claimed := map[*testRecord]bool{}
	claim := func(key declarationKey, file string) {
		candidates := declarations[key]
		var match *testRecord
		for _, record := range candidates {
			if !claimed[record] && ancestry[record].root.runnable == file {
				match = record
				break
			}
		}
		if match == nil {
			for _, record := range candidates {
				if !claimed[record] && ancestry[record].root.runnable == "" {
					match = record
					break
				}
			}
		}
		if match != nil {
			ancestry[match].root.runnable = file
			claimed[match] = true
		}
	}
	for _, suite := range suites {
		claim(declarationKey{suite.parent.path, "suite", suite.suite.Name, suite.suite.Line}, suite.file)
	}
	for _, c := range cases {
		claim(declarationKey{c.parent.path, "test", c.Name, c.Line}, c.parent.file)
	}
	if err := p.resolve(); err != nil {
		return err
	}

	activeByStable := map[string]*execution{}
	activeIDs := map[string]int{}
	for protocolID, active := range p.active {
		if record := p.records[protocolID]; record != nil && record.stableID != "" {
			activeByStable[record.stableID] = active
			activeIDs[record.stableID] = protocolID
		}
	}
	reported := map[declarationKey][]*reportCase{}
	live := map[declarationKey][]*testRecord{}
	for _, c := range cases {
		key := declarationKey{c.parent.file + c.parent.path, "test", c.Name, c.Line}
		reported[key] = append(reported[key], c)
	}
	for _, record := range p.declarations {
		if record.kind != event.KindTest || record.stableID == "" {
			continue
		}
		path := ancestry[record]
		key := declarationKey{path.root.runnable + path.path, "test", *record.found.Name, record.found.Line}
		live[key] = append(live[key], record)
	}
	for key, group := range reported {
		records := live[key]
		ambiguous := len(group) > 1 || len(records) > 1
		matched := map[*testRecord]bool{}
		if ambiguous {
			// Consume known outcomes first. The remaining XML results can fill
			// lost terminals without swapping already-completed declarations.
			byStatus := map[event.Status][]*reportCase{}
			for _, c := range group {
				byStatus[c.status] = append(byStatus[c.status], c)
			}
			for _, record := range records {
				previous, finished := p.terminal[record.stableID]
				queue := byStatus[previous.Status]
				if finished && activeByStable[record.stableID] == nil && len(queue) > 0 {
					queue[0].record, queue[0].preserve = record, true
					byStatus[previous.Status] = queue[1:]
					matched[record] = true
				}
			}
		}
		next := 0
		for _, record := range records {
			if matched[record] {
				continue
			}
			for next < len(group) && group[next].record != nil {
				next++
			}
			if next == len(group) {
				break
			}
			group[next].record = record
			_, finished := p.terminal[record.stableID]
			group[next].preserve = ambiguous && finished && activeByStable[record.stableID] == nil
			next++
		}
	}

	occurrences := map[declarationKey]int{}
	var ensureSuite func(*reportSuite) string
	ensureSuite = func(suite *reportSuite) string {
		if suite.id != "" {
			return suite.id
		}
		if suite.parent == nil {
			suite.id = suite.fileID
			p.ensure(suite.id, "", strings.TrimPrefix(suite.id, "bun:"), event.KindFile, event.Location{File: suite.file})
		} else {
			parent := ensureSuite(suite.parent)
			key := declarationKey{parent, "suite", suite.suite.Name, suite.suite.Line}
			occurrences[key]++
			suite.id = childIdentity(parent, "suite", suite.suite.Name, suite.suite.Line, occurrences[key])
			p.ensure(suite.id, parent, suite.suite.Name, event.KindSuite, event.Location{File: suite.file, Line: suite.suite.Line})
		}
		return suite.id
	}
	for _, c := range cases {
		id := ""
		if c.record != nil {
			id = c.record.stableID
		} else {
			parent := ensureSuite(c.parent)
			key := declarationKey{parent, "test", c.Name, c.Line}
			for {
				occurrences[key]++
				id = childIdentity(parent, "test", c.Name, c.Line, occurrences[key])
				if !p.discovered[id] {
					break
				}
			}
			p.ensure(id, parent, c.Name, event.KindTest, event.Location{File: c.parent.file, Line: c.Line})
		}
		active := activeByStable[id]
		if protocolID, ok := activeIDs[id]; ok {
			delete(p.active, protocolID)
		}
		previous, finished := p.terminal[id]
		if c.preserve || (active == nil && finished && previous.Status == c.status) {
			continue
		}
		var failure *event.Failure
		if c.status.Failing() {
			p.failed = true
			detail := c.Failure
			if c.Error != nil {
				detail = c.Error
			}
			fallback := "Bun test failed"
			if c.status == event.StatusError {
				fallback = "Bun test errored"
				if detail != nil && detail.Type == "TimeoutError" {
					fallback = "Bun test timed out"
				}
			}
			if detail != nil {
				message := strings.TrimSpace(strings.TrimSpace(detail.Message) + "\n" + strings.TrimSpace(detail.Text))
				if message != "" {
					fallback = message
				}
			}
			failure = executionFailure(active, fallback)
			if len(failure.Frames) > 0 {
				f := failure.Frames[0]
				p.locs[id] = event.Location{File: f.File, Line: f.Line, Col: f.Col}
			}
		}
		result := event.NodeFinished(id, c.status, int64(math.Round(c.Time*1000)), failure)
		p.terminal[id] = result
		p.emit(result)
	}
	return nil
}

// declarationAncestry ignores suite source lines: native JUnit can collapse
// same-named siblings, but the inspector retains each case's actual parent.
func (p *runParser) declarationAncestry(record *testRecord) (*testRecord, string) {
	var names []string
	root := record
	for root.found.ParentID != 0 {
		root = p.records[root.found.ParentID]
		if root == nil || root.found == nil || len(names) >= len(p.records) {
			return nil, ""
		}
		names = append(names, *root.found.Name)
	}
	var path strings.Builder
	for i := len(names) - 1; i >= 0; i-- {
		path.WriteByte(0)
		path.WriteString(names[i])
	}
	return root, path.String()
}

func (c junitCase) status() event.Status {
	if c.Skipped != nil {
		return event.StatusSkip
	}
	if c.Error != nil || (c.Failure != nil && c.Failure.Type == "TimeoutError") {
		return event.StatusError
	}
	if c.Failure != nil {
		return event.StatusFail
	}
	return event.StatusPass
}

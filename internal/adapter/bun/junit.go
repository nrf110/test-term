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
	file, path, name string
	line             int
}

type reportSuite struct {
	file string
	path string
}
type reportCase struct {
	junitCase
	parent   *reportSuite
	status   event.Status
	record   *testRecord
	preserve bool
}

// Bun can lose trailing inspector messages, complete duplicate cases out of
// declaration order, and merge same-named JUnit suites. Only live declarations
// prove source, occurrence and parent identity; XML can repair their outcomes.
func (p *runParser) reconcile(data []byte) error {
	var report struct {
		XMLName xml.Name     `xml:"testsuites"`
		Suites  []junitSuite `xml:"testsuite"`
	}
	encoded, err := decodeNativeJUnit(data, &report)
	if err != nil {
		return err
	}
	if encoded {
		for i := range report.Suites {
			restoreJUnitSuite(&report.Suites[i])
		}
	}
	var cases []*reportCase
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
		_, abs, err := fileIdentity(p.root, file)
		if err != nil {
			return err
		}
		node := &reportSuite{file: abs}
		if parent != nil {
			node.path = parent.path + "\x00" + suite.Name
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

	// Live declarations already carry native entrypoint ownership. The final
	// report repairs missing results, never guesses ownership from merged suites.
	type lineage struct {
		root *testRecord
		path string
	}
	ancestry := map[*testRecord]lineage{}
	for _, record := range p.declarations {
		root, path := p.declarationAncestry(record)
		if root == nil {
			continue
		}
		ancestry[record] = lineage{root, path}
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
		key := declarationKey{c.parent.file, c.parent.path, c.Name, c.Line}
		reported[key] = append(reported[key], c)
	}
	for _, record := range p.declarations {
		if record.kind != event.KindTest || record.stableID == "" {
			continue
		}
		path := ancestry[record]
		key := declarationKey{path.root.runnable, path.path, nativeJUnitName(record.found.Name), record.found.Line}
		live[key] = append(live[key], record)
	}
	for key, group := range reported {
		records := live[key]
		if len(group) != len(records) {
			// XML uses entrypoint files even for imported declarations, omits
			// duplicate occurrence IDs, and can merge distinct describe parents.
			// Creating the absent declarations would invent source or hierarchy.
			return fmt.Errorf("unresolved Bun JUnit identity for %q in %s: report has %d cases but inspector has %d matching declarations", key.name, key.file, len(group), len(records))
		}
		if len(group) == 1 {
			group[0].record = records[0]
			continue
		}
		byStatus := map[event.Status][]*reportCase{}
		for _, c := range group {
			byStatus[c.status] = append(byStatus[c.status], c)
		}
		var pending []*testRecord
		for _, record := range records {
			previous, finished := p.terminal[record.stableID]
			if !finished || activeByStable[record.stableID] != nil {
				pending = append(pending, record)
				continue
			}
			queue := byStatus[previous.Status]
			if len(queue) == 0 {
				return fmt.Errorf("ambiguous Bun JUnit outcomes for duplicate %q in %s: report conflicts with completed inspector results", key.name, key.file)
			}
			queue[0].record, queue[0].preserve = record, true
			byStatus[previous.Status] = queue[1:]
		}
		var remaining []*reportCase
		for _, c := range group {
			if c.record == nil {
				remaining = append(remaining, c)
			}
		}
		if len(remaining) > 0 {
			target := remaining[0]
			for _, c := range remaining[1:] {
				if c.status != target.status {
					return fmt.Errorf("ambiguous Bun JUnit outcomes for duplicate %q in %s: missing inspector terminals cannot be assigned in completion order", key.name, key.file)
				}
			}
			sameStatus := 0
			for _, c := range group {
				if c.status != target.status {
					continue
				}
				sameStatus++
				if !sameJUnitFailure(c.Failure, target.Failure) || !sameJUnitFailure(c.Error, target.Error) {
					return fmt.Errorf("ambiguous Bun JUnit failure detail for duplicate %q in %s", key.name, key.file)
				}
			}
			// Identical outcomes do not identify individual completion times.
			if sameStatus > 1 {
				for _, c := range remaining {
					c.Time = 0
				}
			}
		}
		for i, record := range pending {
			remaining[i].record = record
		}
	}

	for _, c := range cases {
		id := c.record.stableID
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

func sameJUnitFailure(a, b *junitFailure) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// nativeJUnitName models the decoded attribute written by Bun 1.3.5's escapeXml:
// https://github.com/oven-sh/bun/blob/bun-v1.3.5/src/cli/test_command.zig
// Its control-character branch writes a numeric entity without advancing the
// pending literal slice. Controls therefore appear both before and inside that
// slice; XML decoding normalizes CR/CRLF only in the literal copy, not entities.
// Transform known live names rather than stripping XML prefixes, which could
// confuse distinct titles or literal entity-looking text.
func nativeJUnitName(name string) string {
	controls := 0
	for i := range len(name) {
		if name[i] < 0x20 {
			controls++
		}
	}
	if controls == 0 {
		return name
	}
	var decoded strings.Builder
	decoded.Grow(len(name) + controls)
	last := 0
	for i := range len(name) {
		switch name[i] {
		case '&', '<', '>', '"', '\'':
			writeJUnitLiteral(&decoded, name[last:i])
			decoded.WriteByte(name[i])
			last = i + 1
		default:
			if name[i] < 0x20 {
				decoded.WriteByte(name[i])
			}
		}
	}
	writeJUnitLiteral(&decoded, name[last:])
	return decoded.String()
}

func writeJUnitLiteral(decoded *strings.Builder, literal string) {
	for {
		i := strings.IndexByte(literal, '\r')
		if i < 0 {
			decoded.WriteString(literal)
			return
		}
		decoded.WriteString(literal[:i])
		decoded.WriteByte('\n')
		literal = literal[i+1:]
		if strings.HasPrefix(literal, "\n") {
			literal = literal[1:]
		}
	}
}

// declarationAncestry ignores suite source lines: native JUnit can collapse
// same-named siblings, but the inspector retains each case's actual parent.
func (p *runParser) declarationAncestry(record *testRecord) (*testRecord, string) {
	var names []string
	root := record
	for depth := 0; root.found.ParentID != 0; depth++ {
		root = p.records[root.found.ParentID]
		if root == nil || root.found == nil || depth >= len(p.records) {
			return nil, ""
		}
		if root.found.Name != "" {
			names = append(names, root.found.Name)
		}
	}
	var path strings.Builder
	for i := len(names) - 1; i >= 0; i-- {
		path.WriteByte(0)
		path.WriteString(nativeJUnitName(names[i]))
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

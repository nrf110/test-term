package bun

import (
	"encoding/xml"
	"fmt"
	"math"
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

// Bun's inspector thread can lose its last queued messages during process exit,
// even after it has written JUnit. Keep live results untouched; the native final
// report fills missing terminals/declarations and reflects final retry outcomes.
func (p *runParser) reconcile(data []byte) error {
	var report struct {
		XMLName xml.Name     `xml:"testsuites"`
		Suites  []junitSuite `xml:"testsuite"`
	}
	if err := xml.Unmarshal(data, &report); err != nil {
		return err
	}
	occurrences := map[declarationKey]int{}
	identity := func(parent, kind, name string, line int) string {
		key := declarationKey{parent, kind, name, line}
		occurrences[key]++
		return childIdentity(parent, kind, name, line, occurrences[key])
	}
	activeByStable := map[string]*execution{}
	activeIDs := map[string]int{}
	for protocolID, active := range p.active {
		if record := p.records[protocolID]; record != nil && record.stableID != "" {
			activeByStable[record.stableID] = active
			activeIDs[record.stableID] = protocolID
		}
	}
	var walk func(junitSuite, string, string) error
	walk = func(suite junitSuite, parent, file string) error {
		if suite.File != "" {
			file = suite.File
		}
		if parent == "" {
			if file == "" {
				file = suite.Name
			}
			id, abs, err := fileIdentity(p.root, file)
			if err != nil {
				return err
			}
			parent = id
			file = abs
			p.ensure(id, "", strings.TrimPrefix(id, "bun:"), event.KindFile, event.Location{File: abs})
		} else {
			_, abs, err := fileIdentity(p.root, file)
			if err != nil {
				return err
			}
			file = abs
			id := identity(parent, "suite", suite.Name, suite.Line)
			p.ensure(id, parent, suite.Name, event.KindSuite, event.Location{File: abs, Line: suite.Line})
			parent = id
		}
		for _, c := range suite.Cases {
			path := file
			if c.File != "" {
				path = c.File
			}
			_, abs, err := fileIdentity(p.root, path)
			if err != nil {
				return err
			}
			id := identity(parent, "test", c.Name, c.Line)
			p.ensure(id, parent, c.Name, event.KindTest, event.Location{File: abs, Line: c.Line})
			status := event.StatusPass
			if c.Skipped != nil {
				status = event.StatusSkip
			} else if c.Error != nil {
				status = event.StatusError
			} else if c.Failure != nil {
				status = event.StatusFail
				if c.Failure.Type == "TimeoutError" {
					status = event.StatusError
				}
			}
			active := activeByStable[id]
			if protocolID, ok := activeIDs[id]; ok {
				delete(p.active, protocolID)
			}
			previous, finished := p.terminal[id]
			if active == nil && finished && previous.Status == status {
				continue
			}
			var failure *event.Failure
			if status.Failing() {
				p.failed = true
				detail := c.Failure
				if c.Error != nil {
					detail = c.Error
				}
				fallback := "Bun test failed"
				if status == event.StatusError {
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
			if c.Time < 0 || math.IsNaN(c.Time) || math.IsInf(c.Time, 0) {
				return fmt.Errorf("invalid duration for Bun test %q", c.Name)
			}
			result := event.NodeFinished(id, status, int64(math.Round(c.Time*1000)), failure)
			p.terminal[id] = result
			p.emit(result)
		}
		for _, child := range suite.Suites {
			if err := walk(child, parent, file); err != nil {
				return err
			}
		}
		return nil
	}
	for _, suite := range report.Suites {
		if err := walk(suite, "", ""); err != nil {
			return err
		}
	}
	return nil
}

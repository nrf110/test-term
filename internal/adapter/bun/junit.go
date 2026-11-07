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
	file, name string
	line       int
}

type reportSuite struct {
	file   string
	name   string
	parent *reportSuite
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
		abs, err := junitFileIdentity(p.root, file)
		if err != nil {
			return err
		}
		node := &reportSuite{file: abs, name: suite.Name, parent: parent}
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
		root  *testRecord
		names []string
	}
	ancestry := map[*testRecord]lineage{}
	for _, record := range p.declarations {
		root, names := p.declarationAncestry(record)
		if root == nil {
			continue
		}
		ancestry[record] = lineage{root, names}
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
		key := declarationKey{file: c.parent.file, name: c.Name, line: c.Line}
		reported[key] = append(reported[key], c)
	}
	reportFiles := make(map[string]string)
	for _, record := range p.declarations {
		if record.kind != event.KindTest || record.stableID == "" {
			continue
		}
		lineage := ancestry[record]
		if lineage.root == nil {
			continue
		}
		file, ok := reportFiles[lineage.root.runnable]
		if !ok {
			var err error
			file, err = p.nativeJUnitFile(lineage.root.runnable)
			if err != nil {
				return err
			}
			reportFiles[lineage.root.runnable] = file
		}
		key := declarationKey{file: file, name: nativeJUnitName(record.found.Name), line: record.found.Line}
		for _, c := range reported[key] {
			if matchesJUnitAncestry(lineage.names, c.parent) {
				live[key] = append(live[key], record)
				break
			}
		}
	}
	for key, group := range reported {
		records := live[key]
		if len(group) != len(records) {
			return fmt.Errorf("unresolved Bun JUnit identity for %q in %s: report has %d cases but inspector has %d matching declarations", key.name, key.file, len(group), len(records))
		}
		if len(group) == 1 {
			group[0].record = records[0]
			continue
		}
		samePath := true
		for _, c := range group[1:] {
			if !sameJUnitAncestry(c.parent, group[0].parent) {
				samePath = false
				break
			}
		}
		if samePath {
			if err := assignSamePathJUnitCases(key, group, records, p.terminal, activeByStable); err != nil {
				return err
			}
			continue
		}
		candidates := make([][]int, len(group))
		for i, c := range group {
			for j, record := range records {
				if matchesJUnitAncestry(ancestry[record].names, c.parent) {
					candidates[i] = append(candidates[i], j)
				}
			}
		}
		degrees := make([]int, len(records))
		for _, list := range candidates {
			for _, j := range list {
				degrees[j]++
			}
		}
		if _, ok := matchJUnitCases(candidates, len(records)); !ok {
			return fmt.Errorf("unresolved Bun JUnit identity for %q in %s: distinct live parents cannot own the reported cases", key.name, key.file)
		}
		for i, c := range group {
			compatible := candidates[i][:0]
			for _, j := range candidates[i] {
				previous, finished := p.terminal[records[j].stableID]
				if (degrees[j] == 1 && len(candidates[i]) == 1) || !finished || activeByStable[records[j].stableID] != nil || previous.Status == c.status {
					compatible = append(compatible, j)
				}
			}
			candidates[i] = compatible
		}
		owners, ok := matchJUnitCases(candidates, len(records))
		if !ok {
			return fmt.Errorf("ambiguous Bun JUnit outcomes for duplicate %q in %s: report conflicts with completed inspector results", key.name, key.file)
		}
		components := junitAssignmentComponents(candidates, owners)
		for j, record := range records {
			chosen := owners[j]
			target := group[chosen]
			previous, finished := p.terminal[record.stableID]
			preserve := finished && activeByStable[record.stableID] == nil && !(degrees[j] == 1 && len(candidates[chosen]) == 1)
			if !preserve {
				alternatives := 0
				for i, list := range candidates {
					if components[i] != components[chosen] {
						continue
					}
					for _, candidate := range list {
						if candidate != j {
							continue
						}
						alternatives++
						if group[i].status != target.status {
							return fmt.Errorf("ambiguous Bun JUnit outcomes for duplicate %q in %s: missing inspector terminals cannot identify the owning parent", key.name, key.file)
						}
						if !sameJUnitFailure(group[i].Failure, target.Failure) || !sameJUnitFailure(group[i].Error, target.Error) {
							return fmt.Errorf("ambiguous Bun JUnit failure detail for duplicate %q in %s", key.name, key.file)
						}
					}
				}
				if alternatives > 1 {
					target.Time = 0
				}
			} else if previous.Status != target.status {
				return fmt.Errorf("ambiguous Bun JUnit outcomes for duplicate %q in %s", key.name, key.file)
			}
			target.record, target.preserve = record, preserve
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

// Native reporting collects the nearest 64 scopes before omitting empty names.
// Inspector "(unnamed)" has no anonymity bit: both an anonymous callback and an
// explicit title produce it. Keep both report interpretations, never mutate the
// live declaration or assume an explicitly named suite was anonymous.
func (p *runParser) declarationAncestry(record *testRecord) (*testRecord, []string) {
	var names []string
	root := record
	for depth := 0; root.found.ParentID != 0; depth++ {
		root = p.records[root.found.ParentID]
		if root == nil || root.found == nil || depth >= len(p.records) {
			return nil, nil
		}
		if depth < 64 {
			names = append(names, nativeJUnitName(root.found.Name))
		}
	}
	for i, j := 0, len(names)-1; i < j; i, j = i+1, j-1 {
		names[i], names[j] = names[j], names[i]
	}
	return root, names
}

// Report scopes share their parent lineage. Compare whole names: decoded native
// titles can contain every separator byte, including NUL.
func sameJUnitAncestry(a, b *reportSuite) bool {
	for a != b {
		if a.parent == nil || b.parent == nil {
			return a.parent == nil && b.parent == nil
		}
		if a.name != b.name {
			return false
		}
		a, b = a.parent, b.parent
	}
	return true
}

func matchesJUnitAncestry(names []string, parent *reportSuite) bool {
	type position struct {
		scope  int
		parent *reportSuite
	}
	var memo map[position]uint8
	var match func(int, *reportSuite) bool
	match = func(scope int, parent *reportSuite) bool {
		for scope >= 0 {
			name := names[scope]
			if name == "" {
				scope--
				continue
			}
			if name == "(unnamed)" {
				key := position{scope, parent}
				if cached := memo[key]; cached != 0 {
					return cached == 2
				}
				ok := match(scope-1, parent)
				if !ok && parent.parent != nil && parent.name == name {
					ok = match(scope-1, parent.parent)
				}
				if memo == nil {
					memo = make(map[position]uint8)
				}
				memo[key] = 1
				if ok {
					memo[key] = 2
				}
				return ok
			}
			if parent.parent == nil || parent.name != name {
				return false
			}
			parent = parent.parent
			scope--
		}
		return parent.parent == nil
	}
	return match(len(names)-1, parent)
}

// Compare the producer's serialized path, not a guessed inverse of escapeXml.
// In particular, a duplicated control can precede the original absolute path.
func (p *runParser) nativeJUnitFile(file string) (string, error) {
	_, root, err := fileIdentity(p.root, p.root)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, file)
	if err != nil {
		return "", err
	}
	if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		file = rel
	}
	return junitFileIdentity(p.root, nativeJUnitName(file))
}

func junitFileIdentity(root, file string) (string, error) {
	// JUnit file attributes are raw filesystem paths, never inspector file URLs.
	if !filepath.IsAbs(file) {
		file = filepath.Join(root, file)
	}
	_, abs, err := fileIdentity(root, file)
	return abs, err
}

// Each record must own exactly one report case. Declaration order cannot prove
// ownership: native JUnit emits in completion order and merges suite names.
func matchJUnitCases(candidates [][]int, count int) ([]int, bool) {
	owners := make([]int, count)
	for i := range owners {
		owners[i] = -1
	}
	seen := make([]int, count)
	var assign func(int, int) bool
	assign = func(row, generation int) bool {
		for _, record := range candidates[row] {
			if seen[record] == generation {
				continue
			}
			seen[record] = generation
			if owners[record] < 0 || assign(owners[record], generation) {
				owners[record] = row
				return true
			}
		}
		return false
	}
	for row := range candidates {
		if !assign(row, row+1) {
			return nil, false
		}
	}
	return owners, true
}

// Alternative perfect assignments are exactly alternating cycles. Strongly
// connected components identify those cycles without enumerating assignments.
func junitAssignmentComponents(candidates [][]int, owners []int) []int {
	indices := make([]int, len(candidates))
	low := make([]int, len(candidates))
	onStack := make([]bool, len(candidates))
	component := make([]int, len(candidates))
	var stack []int
	next, group := 0, 0
	var visit func(int)
	visit = func(row int) {
		next++
		indices[row], low[row] = next, next
		stack = append(stack, row)
		onStack[row] = true
		for _, record := range candidates[row] {
			other := owners[record]
			if indices[other] == 0 {
				visit(other)
				low[row] = min(low[row], low[other])
			} else if onStack[other] {
				low[row] = min(low[row], indices[other])
			}
		}
		if low[row] != indices[row] {
			return
		}
		for {
			last := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			onStack[last] = false
			component[last] = group
			if last == row {
				break
			}
		}
		group++
	}
	for row := range candidates {
		if indices[row] == 0 {
			visit(row)
		}
	}
	return component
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

// Ordinary test.each duplicates all share a report ancestry. Every admitted
// declaration can own any row, so status queues prove outcomes in linear space
// and time; an assignment graph would add no identity information.
func assignSamePathJUnitCases(key declarationKey, group []*reportCase, records []*testRecord, terminal map[string]event.Event, active map[string]*execution) error {
	byStatus := make(map[event.Status][]*reportCase)
	for _, c := range group {
		byStatus[c.status] = append(byStatus[c.status], c)
	}
	var pending []*testRecord
	for _, record := range records {
		previous, finished := terminal[record.stableID]
		if !finished || active[record.stableID] != nil {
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
		if sameStatus > 1 {
			for _, c := range remaining {
				c.Time = 0
			}
		}
	}
	for i, record := range pending {
		remaining[i].record = record
	}
	return nil
}

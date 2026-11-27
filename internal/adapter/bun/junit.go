package bun

import (
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"math"
	"slices"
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
	file     string
	name     string
	parent   *reportSuite
	ancestry int
}
type reportCase struct {
	junitCase
	parent   *reportSuite
	status   event.Status
	record   *testRecord
	preserve bool
	enrich   bool
}

// Intern complete paths as parent/name pairs, not joined strings: native titles
// can contain every delimiter, including NUL. Repeated declarations and merged
// report suites then share one ancestry lookup.
type junitAncestryComponent struct {
	parent int
	name   string
}

type junitAncestryNode struct {
	junitAncestryComponent
	optional bool
}

type junitAncestryIndex struct {
	components map[junitAncestryComponent]int
	nodes      []junitAncestryNode
	matches    map[int][]int
}

func newJUnitAncestryIndex() *junitAncestryIndex {
	return &junitAncestryIndex{
		components: make(map[junitAncestryComponent]int),
		nodes:      []junitAncestryNode{{}},
		matches:    make(map[int][]int),
	}
}

func (index *junitAncestryIndex) intern(parent int, name string) int {
	component := junitAncestryComponent{parent, name}
	if id, ok := index.components[component]; ok {
		return id
	}
	id := len(index.nodes)
	index.components[component] = id
	index.nodes = append(index.nodes, junitAncestryNode{
		junitAncestryComponent: component,
		optional:               name == "(unnamed)" || index.nodes[parent].optional,
	})
	return id
}

func (index *junitAncestryIndex) matching(path int) []int {
	if matches, ok := index.matches[path]; ok {
		return matches
	}
	if !index.nodes[path].optional {
		index.matches[path] = []int{path}
		return index.matches[path]
	}
	var names []string
	for current := path; current != 0; current = index.nodes[current].parent {
		names = append(names, index.nodes[current].name)
	}
	slices.Reverse(names)
	// An inspector "(unnamed)" scope may be present or omitted in XML.
	// Traverse only interned paths, coalescing equivalent interpretations.
	states := []int{0}
	for _, name := range names {
		next := make(map[int]struct{}, len(states))
		for _, parent := range states {
			if name == "(unnamed)" {
				next[parent] = struct{}{}
			}
			if child, ok := index.components[junitAncestryComponent{parent, name}]; ok {
				next[child] = struct{}{}
			}
		}
		states = states[:0]
		for child := range next {
			states = append(states, child)
		}
	}
	index.matches[path] = states
	return states
}

type junitLineage struct {
	root   *testRecord
	path   int
	scopes []*testRecord
}

// The endpoint records identify the concrete ancestry chain, including
// truncation at 64 scopes; an interned path alone merges disjoint suites.
type junitLineageKey struct {
	first, last *testRecord
	path        int
}

func (lineage junitLineage) key() junitLineageKey {
	key := junitLineageKey{path: lineage.path}
	if len(lineage.scopes) > 0 {
		key.first, key.last = lineage.scopes[0], lineage.scopes[len(lineage.scopes)-1]
	}
	return key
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
	index := newJUnitAncestryIndex()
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
		if parent != nil {
			node.ancestry = index.intern(parent.ancestry, node.name)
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
	ancestry := map[*testRecord]junitLineage{}
	for _, record := range p.declarations {
		root, names := p.declarationAncestry(record)
		if root == nil {
			continue
		}
		path := 0
		for _, name := range names {
			if name != "" {
				path = index.intern(path, name)
			}
		}
		var scopes []*testRecord
		for current := record; current.found.ParentID != 0 && len(scopes) < 64; {
			current = p.records[current.found.ParentID]
			scopes = append(scopes, current)
		}
		slices.Reverse(scopes)
		scopes = slices.DeleteFunc(scopes, func(scope *testRecord) bool { return scope.found.Name == "" })
		ancestry[record] = junitLineage{root: root, path: path, scopes: scopes}
	}
	if err := p.resolve(); err != nil {
		return err
	}

	activeByResult := map[string]*execution{}
	activeIDs := map[string]int{}
	for protocolID, active := range p.active {
		if record := p.records[protocolID]; record != nil && record.stableID != "" {
			activeByResult[record.resultID()] = active
			activeIDs[record.resultID()] = protocolID
		}
	}
	reported := map[declarationKey][]*reportCase{}
	reportPaths := map[declarationKey]map[int]bool{}
	live := map[declarationKey][]*testRecord{}
	for _, c := range cases {
		key := declarationKey{file: c.parent.file, name: c.Name, line: c.Line}
		reported[key] = append(reported[key], c)
		if reportPaths[key] == nil {
			reportPaths[key] = make(map[int]bool)
		}
		reportPaths[key][c.parent.ancestry] = true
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
		for _, path := range index.matching(lineage.path) {
			if reportPaths[key][path] {
				live[key] = append(live[key], record)
				break
			}
		}
	}
	// Anonymity belongs to a live suite, not a declaration key. Prove shared
	// include/omit decisions before validating outcomes, so a distinguishing
	// sibling can disambiguate otherwise identical helper declarations.
	constraints := make(map[*testRecord]int8)
	paths := &junitPathConstraints{index: index, cache: make(map[junitPathPattern][]int)}
	// Settle structural evidence first, including uniquely identified result
	// corrections. Then propagate feasible completed-status ancestry across
	// declaration keys before assigning any missing outcomes.
	for _, outcomes := range []bool{false, true} {
		for {
			changed := false
			for key, group := range reported {
				assignment, err := newJUnitAssignment(key, group, live[key], ancestry, constraints, paths, p.terminal, activeByResult, outcomes, nil)
				if err != nil {
					return err
				}
				for j, class := range assignment.records {
					possible, omitted := assignment.possible(j)
					if omitted {
						continue
					}
					for _, record := range class.records {
						lineage := ancestry[record]
						pattern := paths.pattern(lineage, constraints)
						for position, scope := range lineage.scopes {
							if scope.found.Name != "(unnamed)" || constraints[scope] != 0 {
								continue
							}
							bit := uint64(1) << position
							keep, drop := pattern, pattern
							keep.keep |= bit
							drop.drop |= bit
							canKeep := paths.intersects(keep, possible)
							canDrop := paths.intersects(drop, possible)
							if !canKeep && !canDrop {
								return fmt.Errorf("unresolved Bun JUnit identity for %q in %s: conflicting suite ancestry", key.name, key.file)
							}
							if canKeep != canDrop {
								constraints[scope] = -1
								if canKeep {
									constraints[scope] = 1
								}
								changed = true
							}
						}
					}
				}
			}
			if !changed {
				break
			}
		}
	}
	if err := p.assignJUnitCases(reported, live, ancestry, constraints, paths, activeByResult); err != nil {
		return err
	}

	// A clean report may omit declarations excluded by .only or a name filter.
	// Prove every reported owner first, then mark only genuinely unexecuted
	// declarations skipped. An active/retried or completed case cannot be omitted.
	assigned := make(map[string]bool, len(cases))
	for _, c := range cases {
		assigned[c.record.resultID()] = true
	}
	var omitted []*testRecord
	for _, record := range p.declarations {
		if record.kind != event.KindTest || record.stableID == "" || assigned[record.resultID()] {
			continue
		}
		if _, finished := p.terminal[record.resultID()]; finished || activeByResult[record.resultID()] != nil {
			return fmt.Errorf("unresolved Bun JUnit identity for %q: report omits an executed inspector declaration", record.found.Name)
		}
		omitted = append(omitted, record)
	}

	for _, c := range cases {
		id := c.record.stableID
		key := c.record.resultID()
		active := activeByResult[key]
		if protocolID, ok := activeIDs[key]; ok {
			delete(p.active, protocolID)
		}
		previous, finished := p.terminal[key]
		if c.preserve && !c.enrich {
			continue
		}
		sameTerminal := active == nil && finished && previous.Status == c.status
		if sameTerminal && !c.record.failureFallback {
			continue
		}
		var message string
		detail := c.Failure
		if c.Error != nil {
			detail = c.Error
		}
		if c.status.Failing() {
			if detail != nil {
				message = strings.TrimSpace(strings.TrimSpace(detail.Message) + "\n" + strings.TrimSpace(detail.Text))
			}
		}
		if sameTerminal {
			// All feasible report assignments agree on this failure detail.
			// Keep its live timing and never replace actual inspector detail.
			if message != "" {
				previous.Failure = &event.Failure{Message: message}
				c.record.failureFallback = false
				p.complete(c.record, previous)
			}
			continue
		}
		if !c.record.superseded {
			if c.record.location != nil {
				p.locs[id] = *c.record.location
			} else {
				delete(p.locs, id)
			}
		}
		var failure *event.Failure
		if c.status.Failing() {
			p.failed = true
			fallback := "Bun test failed"
			if c.status == event.StatusError {
				fallback = "Bun test errored"
				if detail != nil && detail.Type == "TimeoutError" {
					fallback = "Bun test timed out"
				}
			}
			if message != "" {
				fallback = message
			}
			failure = executionFailure(active, fallback)
			if len(failure.Frames) > 0 && !c.record.superseded {
				frame := failure.Frames[0]
				p.locs[id] = event.Location{File: frame.File, Line: frame.Line, Col: frame.Col}
			}
		}
		result := event.NodeFinished(id, c.status, int64(math.Round(c.Time*1000)), failure)
		p.complete(c.record, result)
	}
	for _, record := range omitted {
		result := event.NodeFinished(record.stableID, event.StatusSkip, 0, nil)
		p.complete(record, result)
	}
	return nil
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

// Compare the producer's serialized path, not a guessed inverse of escapeXml.
// In particular, a duplicated control can precede the original absolute path.
func (p *runParser) nativeJUnitFile(file string) (string, error) {
	_, root, err := fileIdentity(p.root, p.root)
	if err != nil {
		return "", err
	}
	// Bun strips the working-directory string prefix, even when it ends in
	// the middle of a sibling directory's name (project-other -> -other).
	// This is only a report comparison key; live ownership stays physical.
	if strings.HasPrefix(file, root) {
		file = strings.TrimPrefix(strings.TrimPrefix(file, root), "/")
	}
	return junitFileIdentity(p.root, nativeJUnitName(file))
}

func junitFileIdentity(root, file string) (string, error) {
	// JUnit file attributes are raw filesystem paths, never inspector file URLs.
	root, err := absolutePath(root)
	if err != nil {
		return "", err
	}
	_, abs, err := fileIdentity(root, joinPath(root, file))
	return abs, err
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

// Repeated declarations are capacities, not individual graph vertices. A
// root/helper plus thousands of optional unnamed scopes therefore has only a
// handful of ancestry/outcome classes, even though its expanded graph is dense.
type junitPathPattern struct {
	path       int
	keep, drop uint64
}

type junitPathConstraints struct {
	index *junitAncestryIndex
	cache map[junitPathPattern][]int
}

func (paths *junitPathConstraints) pattern(lineage junitLineage, constraints map[*testRecord]int8) junitPathPattern {
	pattern := junitPathPattern{path: lineage.path}
	for i, scope := range lineage.scopes {
		switch constraints[scope] {
		case 1:
			pattern.keep |= uint64(1) << i
		case -1:
			pattern.drop |= uint64(1) << i
		}
	}
	return pattern
}

func (paths *junitPathConstraints) matching(pattern junitPathPattern) []int {
	if matches, ok := paths.cache[pattern]; ok {
		return matches
	}
	var names []string
	for current := pattern.path; current != 0; current = paths.index.nodes[current].parent {
		names = append(names, paths.index.nodes[current].name)
	}
	slices.Reverse(names)
	states := []int{0}
	next := make(map[int]bool)
	for i, name := range names {
		clear(next)
		bit := uint64(1) << i
		for _, parent := range states {
			if name == "(unnamed)" && pattern.keep&bit == 0 {
				next[parent] = true
			}
			if pattern.drop&bit == 0 {
				if child, ok := paths.index.components[junitAncestryComponent{parent, name}]; ok {
					next[child] = true
				}
			}
		}
		states = states[:0]
		for child := range next {
			states = append(states, child)
		}
	}
	slices.Sort(states)
	paths.cache[pattern] = states
	return states
}

// A single possible report path needs no traversal of unrelated report branches.
// Match its reversed components in place; descending updates retain the previous
// optional-scope state. Native report windows have at most 64 components.
func (paths *junitPathConstraints) intersects(pattern junitPathPattern, possible map[int]bool) bool {
	if len(possible) != 1 {
		return intersectsJUnitPaths(paths.matching(pattern), possible)
	}
	for path, allowed := range possible {
		if !allowed {
			return false
		}
		var target [64]string
		length := 0
		for current := path; current != 0; current = paths.index.nodes[current].parent {
			if length == len(target) {
				return intersectsJUnitPaths(paths.matching(pattern), possible)
			}
			target[length] = paths.index.nodes[current].name
			length++
		}
		depth := 0
		for current := pattern.path; current != 0; current = paths.index.nodes[current].parent {
			depth++
		}
		var states [65]bool
		states[0] = true
		for current := pattern.path; current != 0; current = paths.index.nodes[current].parent {
			depth--
			bit := uint64(1) << depth
			name := paths.index.nodes[current].name
			for at := length; at >= 0; at-- {
				states[at] = name == "(unnamed)" && pattern.keep&bit == 0 && states[at] ||
					at > 0 && pattern.drop&bit == 0 && states[at-1] && target[at-1] == name
			}
		}
		return states[length]
	}
	return false
}

func intersectsJUnitPaths(a []int, b map[int]bool) bool {
	for _, path := range a {
		if b[path] {
			return true
		}
	}
	return false
}

type junitRecordClass struct {
	records         []*testRecord
	paths           []int
	status          event.Status
	finished        bool
	preserve        bool
	ambiguousTime   bool
	ambiguousDetail bool
}

type junitOutcomeKey struct {
	path           int
	status         event.Status
	failure, error junitFailure
	hasFailure     bool
	hasError       bool
	omitted        bool
}

type junitOutcomeClass struct {
	key   junitOutcomeKey
	cases []*reportCase
	count int
}

type junitClassEdge struct {
	row, record int
	edge        int
}

type junitAssignment struct {
	records     []junitRecordClass
	rows        []junitOutcomeClass
	edges       []junitClassEdge
	recordEdges [][]int
	graph       junitFlow
	components  []int
}

type junitCouplingGroup struct {
	key     declarationKey
	cases   []*reportCase
	records []*testRecord
}

// Flows are a relaxation when several declarations share an optional suite:
// a capacity can otherwise send one child to the root and its sibling below
// "(unnamed)". Keep the compressed flow, but prove every competing outcome
// against a single include/omit decision for each live suite.
func (p *runParser) assignJUnitCases(reported map[declarationKey][]*reportCase, live map[declarationKey][]*testRecord, ancestry map[*testRecord]junitLineage, constraints map[*testRecord]int8, paths *junitPathConstraints, active map[string]*execution) error {
	solver := &junitCoupling{
		parser: p, ancestry: ancestry, constraints: constraints, paths: paths, active: active,
		preserve: make(map[*testRecord]bool),
	}
	var relaxed []*junitAssignment
	uses := make(map[*testRecord]int)
	for key, cases := range reported {
		a, err := newJUnitAssignment(key, cases, live[key], ancestry, constraints, paths, p.terminal, active, true, nil)
		if err != nil {
			return err
		}
		solver.groups = append(solver.groups, junitCouplingGroup{key, cases, live[key]})
		relaxed = append(relaxed, a)
		for _, class := range a.records {
			for _, record := range class.records {
				solver.preserve[record] = class.preserve
				for _, scope := range ancestry[record].scopes {
					if scope.found.Name == "(unnamed)" && constraints[scope] == 0 {
						uses[scope]++
					}
				}
			}
		}
	}
	shared := false
	for _, count := range uses {
		shared = shared || count > 1
	}
	if !shared {
		for i, a := range relaxed {
			if err := a.assign(solver.groups[i].key); err != nil {
				return err
			}
		}
		return nil
	}
	var witness []*junitAssignment
	ambiguousTime := make(map[*testRecord]bool)
	ambiguousDetail := make(map[*testRecord]bool)
	for _, groupIDs := range solver.partition() {
		component := &junitCoupling{
			parser: p, ancestry: ancestry, constraints: constraints, paths: paths, active: active,
			preserve: solver.preserve, failed: make(map[int]bool),
			states: make(map[junitCouplingState]int), targets: make(map[junitLineageKey]int),
			groups: make([]junitCouplingGroup, len(groupIDs)),
		}
		componentRelaxed := make([]*junitAssignment, len(groupIDs))
		for i, id := range groupIDs {
			component.groups[i] = solver.groups[id]
			componentRelaxed[i] = relaxed[id]
		}
		component.buildMemoTree()
		assignments, err := component.prove(componentRelaxed, ambiguousTime, ambiguousDetail)
		if err != nil {
			return err
		}
		witness = append(witness, assignments...)
	}
	for _, a := range witness {
		a.apply(ambiguousTime, ambiguousDetail)
	}
	return nil
}

func (solver *junitCoupling) prove(relaxed []*junitAssignment, ambiguousTime, ambiguousDetail map[*testRecord]bool) ([]*junitAssignment, error) {
	witness, err := solver.find(nil)
	if err != nil {
		return nil, err
	}
	solver.remember(witness)
	chosen := make(map[*testRecord]junitOutcomeKey)
	for _, a := range witness {
		a.eachChosen(func(record *testRecord, row junitOutcomeKey) { chosen[record] = row })
	}
	for i, a := range relaxed {
		key := solver.groups[i].key
		for j, class := range a.records {
			var candidates []junitOutcomeClass
			for _, edgeID := range a.recordEdges[j] {
				edge := a.edges[edgeID]
				if a.viable(edge) {
					row := a.rows[edge.row]
					candidates = append(candidates, row)
				}
			}
			for _, record := range class.records {
				previous := chosen[record]
				ambiguous := false
				for _, row := range candidates {
					if row.key == previous {
						ambiguous = row.count > 1 && !row.key.omitted
						break
					}
				}
				for _, row := range candidates {
					// The selected row is already proved. Only ask about timing
					// alternatives while it can still have a unique report case.
					timing := !class.preserve && !ambiguous && !row.key.omitted && row.key != previous
					identity := previous.omitted != row.key.omitted
					detail := previous.failure != row.key.failure || previous.error != row.key.error ||
						previous.hasFailure != row.key.hasFailure || previous.hasError != row.key.hasError
					outcome := !class.preserve && (previous.status != row.key.status || detail)
					enrichment := class.preserve && record.failureFallback && !ambiguousDetail[record] && detail
					if !identity && !outcome && !timing && !enrichment {
						continue
					}
					if !solver.allows(junitRecordChoice{record: record, row: row.key}) {
						continue
					}
					if identity {
						return nil, fmt.Errorf("unresolved Bun JUnit identity for %q in %s: report cannot identify omitted declarations", key.name, key.file)
					}
					if outcome {
						if previous.status != row.key.status {
							return nil, fmt.Errorf("ambiguous Bun JUnit outcomes for duplicate %q in %s: missing inspector terminals cannot identify the owning parent", key.name, key.file)
						}
						return nil, fmt.Errorf("ambiguous Bun JUnit failure detail for duplicate %q in %s", key.name, key.file)
					}
					if enrichment {
						ambiguousDetail[record] = true
					}
					ambiguous = true
				}
				if ambiguous {
					ambiguousTime[record] = true
				}
			}
		}
	}
	return witness, nil
}

type junitCoupling struct {
	parser       *runParser
	groups       []junitCouplingGroup
	ancestry     map[*testRecord]junitLineage
	constraints  map[*testRecord]int8
	targets      map[junitLineageKey]int
	paths        *junitPathConstraints
	active       map[string]*execution
	preserve     map[*testRecord]bool
	nodes        []junitCouplingNode
	states       map[junitCouplingState]int
	failed       map[int]bool
	targetProofs map[junitLineageTarget]bool
	proved       map[junitRecordChoice]bool
}

// Memoize equivalent declaration subtrees, not protocol IDs or expanded edges.
// Permuting indistinguishable repeated suites must not explore the same failed
// cardinality problem exponentially many times. Only failed equivalence states
// are cached here; successful choices are proved for their actual live records.
type junitCouplingNode struct {
	record   *testRecord
	label    int
	children []int
}

type junitCouplingState struct {
	label    int
	decision int8
	children string
	selected bool
	row      junitOutcomeKey
	targeted bool
	target   int
}

type junitLineageTarget struct {
	lineage junitLineageKey
	target  int
}

// A declaration key is one capacity constraint, even when its records occupy
// disjoint suites. Keys sharing an unresolved live scope must also share a
// proof, including siblings and overlapping native scope windows. Report paths
// alone do not couple keys: their include/omit choices belong to live scopes.
func (s *junitCoupling) partition() [][]int {
	parent := make([]int, len(s.groups))
	for i := range parent {
		parent[i] = -1
	}
	var find func(int) int
	find = func(id int) int {
		if parent[id] < 0 {
			return id
		}
		parent[id] = find(parent[id])
		return parent[id]
	}
	byScope := make(map[*testRecord]int)
	for i, group := range s.groups {
		for _, record := range group.records {
			for _, scope := range s.ancestry[record].scopes {
				if scope.found.Name != "(unnamed)" || s.constraints[scope] != 0 {
					continue
				}
				previous, seen := byScope[scope]
				if !seen {
					byScope[scope] = i
					continue
				}
				a, b := find(previous), find(i)
				if a == b {
					continue
				}
				if parent[a] > parent[b] {
					a, b = b, a
				}
				parent[a] += parent[b]
				parent[b] = a
			}
		}
	}
	var components [][]int
	byRoot := make(map[int]int)
	for i := range s.groups {
		root := find(i)
		component, seen := byRoot[root]
		if !seen {
			component = len(components)
			byRoot[root] = component
			components = append(components, nil)
		}
		components[component] = append(components[component], i)
	}
	return components
}

func (s *junitCoupling) buildMemoTree() {
	type label struct {
		kind     event.Kind
		name     string
		key      declarationKey
		path     int
		status   event.Status
		executed bool
		preserve bool
	}
	keys := make(map[*testRecord]declarationKey)
	for _, group := range s.groups {
		for _, record := range group.records {
			keys[record] = group.key
		}
	}
	labels := make(map[label]int)
	nodes := make(map[*testRecord]int)
	s.nodes = append(s.nodes, junitCouplingNode{})
	add := func(record *testRecord) {
		if _, exists := nodes[record]; exists {
			return
		}
		k := label{kind: record.kind, name: record.found.Name}
		if record.kind == event.KindTest {
			k.key, k.path = keys[record], s.ancestry[record].path
			previous, finished := s.parser.terminal[record.resultID()]
			k.status = previous.Status
			k.executed = finished || s.active[record.resultID()] != nil
			k.preserve = s.preserve[record]
		}
		id, ok := labels[k]
		if !ok {
			id = len(labels) + 1
			labels[k] = id
		}
		nodes[record] = len(s.nodes)
		s.nodes = append(s.nodes, junitCouplingNode{record: record, label: id})
	}
	// Only represented native windows affect this component. Scanning every
	// parser declaration here would repeat unrelated work for each partition.
	parents := make(map[*testRecord]*testRecord)
	for _, group := range s.groups {
		for _, record := range group.records {
			var parent *testRecord
			for _, scope := range s.ancestry[record].scopes {
				add(scope)
				if parent != nil {
					parents[scope] = parent
				}
				parent = scope
			}
			add(record)
			parents[record] = parent
		}
	}
	for i := 1; i < len(s.nodes); i++ {
		record := s.nodes[i].record
		parent := nodes[parents[record]]
		s.nodes[parent].children = append(s.nodes[parent].children, i)
	}
}

// A coherent witness proves every chosen record/outcome pair, not just the
// forced choice that found it. Siblings on the same concrete lineage often
// exchange report paths together across thousands of declaration keys. Reuse
// those exact successful choices instead of rebuilding every flow per sibling.
// Unseen choices still require the full global proof; a relaxed flow alone
// cannot establish either ambiguous timing or a uniquely recoverable duration.
func (s *junitCoupling) remember(assignments []*junitAssignment) {
	if s.proved == nil {
		s.proved = make(map[junitRecordChoice]bool)
	}
	for _, a := range assignments {
		a.eachChosen(func(record *testRecord, row junitOutcomeKey) {
			s.proved[junitRecordChoice{record: record, row: row}] = true
		})
	}
}

func (s *junitCoupling) allows(choice junitRecordChoice) bool {
	if s.proved[choice] {
		return true
	}
	if !choice.row.omitted {
		// Prove the concrete lineage without selecting an individual child.
		// These root queries share fixed completed/executed constraints and no
		// other target bindings. Endpoint records retain concrete identity,
		// including overlapping 64-scope windows; names alone are not a key.
		// A failed outcome query is narrower and cannot disprove this target:
		// another child may have a different status, detail, or omission.
		target := junitLineageTarget{s.ancestry[choice.record].key(), choice.row.path}
		possible, known := s.targetProofs[target]
		if !known {
			s.targets[target.lineage] = target.target
			witness, err := s.find(nil)
			delete(s.targets, target.lineage)
			possible = err == nil
			if s.targetProofs == nil {
				s.targetProofs = make(map[junitLineageTarget]bool)
			}
			s.targetProofs[target] = possible
			if possible {
				s.remember(witness)
			}
		}
		if !possible {
			return false
		}
		if s.proved[choice] {
			return true
		}
	}
	// Selected-child keys contain that child's identity all the way to the
	// root. Keep them only for this search, not once per sibling for the run.
	states, failed := s.states, s.failed
	s.states, s.failed = make(map[junitCouplingState]int), make(map[int]bool)
	defer func() { s.states, s.failed = states, failed }()
	witness, err := s.find(&choice)
	if err != nil {
		return false
	}
	s.remember(witness)
	return true
}

func (s *junitCoupling) state(choice *junitRecordChoice) int {
	var visit func(int) int
	visit = func(index int) int {
		node := s.nodes[index]
		children := make([]int, len(node.children))
		for i, child := range node.children {
			children[i] = visit(child)
		}
		slices.Sort(children)
		data := make([]byte, 0, len(children)*8)
		for _, child := range children {
			data = binary.LittleEndian.AppendUint64(data, uint64(child))
		}
		key := junitCouplingState{label: node.label, decision: s.constraints[node.record], children: string(data)}
		if choice != nil && choice.record == node.record {
			key.selected, key.row = true, choice.row
		}
		if node.record != nil && node.record.kind == event.KindTest {
			key.target, key.targeted = s.targets[s.ancestry[node.record].key()]
		}
		if id, ok := s.states[key]; ok {
			return id
		}
		id := len(s.states) + 1
		s.states[key] = id
		return id
	}
	return visit(0)
}

func (s *junitCoupling) find(choice *junitRecordChoice) ([]*junitAssignment, error) {
	unresolved := fmt.Errorf("unresolved Bun JUnit identity: live suites cannot share the reported ancestry")
	// A forced outcome also fixes its entire concrete lineage's report target.
	// Use the same binding as target branches, including across declaration keys.
	if choice != nil && !choice.row.omitted {
		key := s.ancestry[choice.record].key()
		if target, bound := s.targets[key]; bound {
			if target != choice.row.path {
				return nil, unresolved
			}
		} else {
			s.targets[key] = choice.row.path
			defer delete(s.targets, key)
		}
	}
	state := s.state(choice)
	if s.failed[state] {
		return nil, unresolved
	}
	assignments := make([]*junitAssignment, 0, len(s.groups))
	policy := &junitAssignmentPolicy{choice: choice, preserve: s.preserve, targets: s.targets}
	for _, group := range s.groups {
		a, err := newJUnitAssignment(group.key, group.cases, group.records, s.ancestry, s.constraints, s.paths, s.parser.terminal, s.active, true, policy)
		if err != nil {
			s.failed[state] = true
			return nil, err
		}
		assignments = append(assignments, a)
	}
	coherent, lineage := s.coherent(assignments)
	if coherent {
		return assignments, nil
	}
	if lineage != nil {
		// Branch on report paths, not equivalent include/omit subsets. Every
		// sibling on this concrete lineage must consume the same target.
		key := lineage.key()
		reported := make(map[int]bool)
		for _, assignment := range assignments {
			for _, row := range assignment.rows {
				if !row.key.omitted {
					reported[row.key.path] = true
				}
			}
		}
		for _, target := range s.paths.matching(s.paths.pattern(*lineage, s.constraints)) {
			if !reported[target] {
				continue
			}
			s.targets[key] = target
			result, err := s.find(choice)
			if err == nil {
				delete(s.targets, key)
				return result, nil
			}
			unresolved = err
		}
		// A focused run can omit every declaration on this lineage. Merely
		// trying its report paths cannot force the relaxed flow to replace
		// that owner with an optional declaration on another concrete branch.
		s.targets[key] = -1
		if result, err := s.find(choice); err == nil {
			delete(s.targets, key)
			return result, nil
		} else {
			unresolved = err
		}
		delete(s.targets, key)
	}
	s.failed[state] = true
	return nil, unresolved
}

type junitPathRequirement struct {
	lineage junitLineage
	target  int
}

// Check the chosen compressed flow jointly, rather than choosing the optional
// scopes separately for each report path. Equal concrete lineages are one
// requirement, including siblings from different declaration keys.
func (s *junitCoupling) coherent(assignments []*junitAssignment) (bool, *junitLineage) {
	targets := make(map[junitLineageKey]int)
	var requirements []junitPathRequirement
	var conflicting *junitLineage
	for _, a := range assignments {
		a.eachChosen(func(record *testRecord, row junitOutcomeKey) {
			if conflicting != nil || row.omitted {
				return
			}
			lineage := s.ancestry[record]
			key := lineage.key()
			if target, seen := targets[key]; seen {
				if target != row.path {
					conflicting = &lineage
				}
				return
			}
			targets[key] = row.path
			requirements = append(requirements, junitPathRequirement{lineage, row.path})
		})
		if conflicting != nil {
			return false, conflicting
		}
	}
	if s.matchRequirements(requirements) {
		return true, nil
	}
	// Feasibility already considers every shared include/omit interpretation.
	// A different flow can only help by changing a concrete lineage's target;
	// branching on its individual scopes would enumerate equivalent prefixes.
	for _, requirement := range requirements {
		if _, bound := s.targets[requirement.lineage.key()]; !bound {
			lineage := requirement.lineage
			return false, &lineage
		}
	}
	return false, nil
}

type junitRequirementPosition struct {
	requirement int
	incoming    int
	terminal    bool
}

type junitRequirementNode struct {
	scope     *testRecord
	name      string
	parent    int
	children  []int
	positions []junitRequirementPosition
	memo      map[string]bool
}

// Run the report-path automata together over the concrete scope forest. At a
// shared scope every active requirement makes the same keep/drop transition.
// Memoizing their consumed prefixes coalesces all equivalent choices (for
// example, the exponentially many subsets of a long unnamed prefix).
//
// Requirements can start at different nodes because Bun retains only the
// nearest 64 scopes. A new requirement starts its own automaton there, without
// resetting requirements already traversing that scope. Disjoint branches
// share no later choices and can be checked independently.
func (s *junitCoupling) matchRequirements(requirements []junitPathRequirement) bool {
	nodes := []junitRequirementNode{{}}
	byScope := make(map[*testRecord]int)
	targets := make([][]string, len(requirements))
	for i, requirement := range requirements {
		for path := requirement.target; path != 0; path = s.paths.index.nodes[path].parent {
			targets[i] = append(targets[i], s.paths.index.nodes[path].name)
		}
		slices.Reverse(targets[i])
		if len(requirement.lineage.scopes) == 0 {
			if len(targets[i]) != 0 {
				return false
			}
			continue
		}
		parent, incoming := 0, -1
		for j, scope := range requirement.lineage.scopes {
			id, ok := byScope[scope]
			if !ok {
				id = len(nodes)
				byScope[scope] = id
				nodes = append(nodes, junitRequirementNode{scope: scope, name: nativeJUnitName(scope.found.Name)})
			}
			if parent != 0 {
				nodes[id].parent = parent
			}
			position := len(nodes[id].positions)
			nodes[id].positions = append(nodes[id].positions, junitRequirementPosition{
				requirement: i,
				incoming:    incoming,
				terminal:    j == len(requirement.lineage.scopes)-1,
			})
			parent, incoming = id, position
		}
	}
	for i := 1; i < len(nodes); i++ {
		parent := nodes[i].parent
		nodes[parent].children = append(nodes[parent].children, i)
	}
	decisions, feasible := s.requirementCardinalities(nodes, requirements, targets, byScope)
	if !feasible {
		return false
	}
	var visit func(int, []byte) bool
	visit = func(id int, consumed []byte) bool {
		node := &nodes[id]
		key := string(consumed)
		if feasible, seen := node.memo[key]; seen {
			return feasible
		}
		name := node.name
		decision := decisions[id]
		next := make([]byte, len(consumed))
		for _, keep := range []bool{false, true} {
			if (!keep && (name != "(unnamed)" || decision == 1)) || (keep && decision == -1) {
				continue
			}
			feasible := true
			for i, position := range node.positions {
				at := int(consumed[i])
				target := targets[position.requirement]
				if keep {
					if at == len(target) || target[at] != name {
						feasible = false
						break
					}
					at++
				}
				if position.terminal && at != len(target) {
					feasible = false
					break
				}
				next[i] = byte(at)
			}
			if !feasible {
				continue
			}
			for _, childID := range node.children {
				child := &nodes[childID]
				positions := make([]byte, len(child.positions))
				for i, position := range child.positions {
					if position.incoming >= 0 {
						positions[i] = next[position.incoming]
					}
				}
				if !visit(childID, positions) {
					feasible = false
					break
				}
			}
			if feasible {
				if node.memo == nil {
					node.memo = make(map[string]bool)
				}
				node.memo[key] = true
				return true
			}
		}
		if node.memo == nil {
			node.memo = make(map[string]bool)
		}
		node.memo[key] = false
		return false
	}
	for _, root := range nodes[0].children {
		if !visit(root, make([]byte, len(nodes[root].positions))) {
			return false
		}
	}
	return true
}

// Every report path fixes the number of kept scopes on its concrete window,
// regardless of their names. Represent those totals as differences between
// forest-prefix counts. Equalities merge count vertices with an offset; bounds
// on parallel edges then expose forced decisions across shifted windows. For
// example, adjacent 64-scope windows whose totals decrease by one must keep
// the departing scope and drop the arriving scope. Propagate those equalities
// before running the ordered-name automata, rather than remembering all early
// include/omit combinations in their consumed-prefix vector.
// Mandatory named scopes also fix prefix totals: optional "(unnamed)" scopes
// cannot consume a named report component. Pair named components in order and
// constrain both sides of each anchor before exploring include/omit choices.
//
// This is only a pruning step: the automata still prove the complete ordered
// paths, including constraints not settled by parallel-edge bounds.
func (s *junitCoupling) requirementCardinalities(nodes []junitRequirementNode, requirements []junitPathRequirement, targets [][]string, byScope map[*testRecord]int) ([]int8, bool) {
	parent := make([]int, len(nodes))
	offset := make([]int, len(nodes))
	size := make([]int, len(nodes))
	for i := range parent {
		parent[i], size[i] = i, 1
	}
	var find func(int) int
	find = func(id int) int {
		if parent[id] != id {
			previous := parent[id]
			parent[id] = find(previous)
			offset[id] += offset[previous]
		}
		return parent[id]
	}
	// count[b] - count[a] = difference.
	join := func(a, b, difference int) bool {
		ra, rb := find(a), find(b)
		difference += offset[a] - offset[b]
		if ra == rb {
			return difference == 0
		}
		if size[ra] < size[rb] {
			parent[ra], offset[ra] = rb, -difference
			size[rb] += size[ra]
		} else {
			parent[rb], offset[rb] = ra, difference
			size[ra] += size[rb]
		}
		return true
	}
	decisions := make([]int8, len(nodes))
	for id := 1; id < len(nodes); id++ {
		decision := s.constraints[nodes[id].scope]
		if nodes[id].scope.found.Name != "(unnamed)" {
			decision = 1
		}
		decisions[id] = decision
		if decision != 0 {
			kept := 0
			if decision == 1 {
				kept = 1
			}
			if !join(nodes[id].parent, id, kept) {
				return nil, false
			}
		}
	}
	for i, requirement := range requirements {
		scopes := requirement.lineage.scopes
		if len(scopes) == 0 {
			continue
		}
		first, last := byScope[scopes[0]], byScope[scopes[len(scopes)-1]]
		if !join(nodes[first].parent, last, len(targets[i])) {
			return nil, false
		}
		// Every non-unnamed component has exactly one mandatory named scope.
		// Even repeated names pair in order, since optional scopes can only
		// contribute "(unnamed)". Their positions fix window-prefix counts.
		at := 0
		for _, scope := range scopes {
			id := byScope[scope]
			name := nodes[id].name
			if name == "(unnamed)" {
				continue
			}
			for at < len(targets[i]) && targets[i][at] == "(unnamed)" {
				at++
			}
			if at == len(targets[i]) || targets[i][at] != name ||
				!join(nodes[first].parent, id, at+1) {
				return nil, false
			}
			at++
		}
		for ; at < len(targets[i]); at++ {
			if targets[i][at] != "(unnamed)" {
				return nil, false
			}
		}
	}
	type edge struct{ from, to int }
	type bound struct{ lower, upper int }
	bounds := make(map[edge]bound, len(nodes))
	for {
		clear(bounds)
		for id := 1; id < len(nodes); id++ {
			before := nodes[id].parent
			a, b := find(before), find(id)
			difference := offset[id] - offset[before]
			if a == b {
				if difference < 0 || difference > 1 {
					return nil, false
				}
				decisions[id] = -1
				if difference == 1 {
					decisions[id] = 1
				}
				continue
			}
			lower, upper := -difference, 1-difference
			if a > b {
				a, b, lower, upper = b, a, -upper, -lower
			}
			key := edge{a, b}
			if previous, ok := bounds[key]; ok {
				lower, upper = max(lower, previous.lower), min(upper, previous.upper)
			}
			if lower > upper {
				return nil, false
			}
			bounds[key] = bound{lower, upper}
		}
		changed := false
		for edge, bound := range bounds {
			if bound.lower != bound.upper {
				continue
			}
			// Earlier joins in this pass may already have merged this pair.
			a, b := find(edge.from), find(edge.to)
			if !join(edge.from, edge.to, bound.lower) {
				return nil, false
			}
			changed = changed || a != b
		}
		if !changed {
			return decisions, true
		}
	}
}

func (a *junitAssignment) eachChosen(visit func(*testRecord, junitOutcomeKey)) {
	cursor := make([]int, len(a.records))
	for _, edge := range a.edges {
		e := a.graph[edge.row][edge.edge]
		for range e.initial - e.capacity {
			record := a.records[edge.record].records[cursor[edge.record]]
			cursor[edge.record]++
			visit(record, a.rows[edge.row].key)
		}
	}
}

type junitRecordChoice struct {
	record *testRecord
	row    junitOutcomeKey
}

type junitAssignmentPolicy struct {
	choice   *junitRecordChoice
	preserve map[*testRecord]bool
	targets  map[junitLineageKey]int
}

func newJUnitAssignment(key declarationKey, cases []*reportCase, records []*testRecord, ancestry map[*testRecord]junitLineage, constraints map[*testRecord]int8, paths *junitPathConstraints, terminal map[string]event.Event, active map[string]*execution, outcomes bool, policy *junitAssignmentPolicy) (*junitAssignment, error) {
	unresolved := func() error {
		return fmt.Errorf("unresolved Bun JUnit identity for %q in %s: distinct live parents cannot own the reported cases or omitted declarations", key.name, key.file)
	}
	if len(cases) > len(records) {
		return nil, unresolved()
	}
	a := &junitAssignment{}
	type recordKey struct {
		pattern  junitPathPattern
		status   event.Status
		finished bool
		executed bool
		preserve bool
		selected bool
		targeted bool
		target   int
	}
	recordClasses := make(map[recordKey]int)
	for _, record := range records {
		pattern := paths.pattern(ancestry[record], constraints)
		previous, finished := terminal[record.resultID()]
		finished = finished && active[record.resultID()] == nil
		k := recordKey{pattern: pattern, finished: finished}
		if outcomes && finished {
			k.status = previous.Status
		}
		// An active execution and a completed execution must both be present
		// in the report, even during structural (status-independent) proof.
		executed := finished || active[record.resultID()] != nil
		k.executed = executed
		if policy != nil {
			k.preserve = policy.preserve[record]
			k.selected = policy.choice != nil && policy.choice.record == record
			k.target, k.targeted = policy.targets[ancestry[record].key()]
		}
		if !outcomes {
			k.finished = executed
		}
		j, ok := recordClasses[k]
		if !ok {
			j = len(a.records)
			recordClasses[k] = j
			classPaths := paths.matching(pattern)
			if k.targeted {
				if position, ok := slices.BinarySearch(classPaths, k.target); ok {
					classPaths = classPaths[position : position+1]
				} else {
					classPaths = nil
				}
			}
			a.records = append(a.records, junitRecordClass{paths: classPaths, status: k.status, finished: executed, preserve: outcomes && finished})
			if policy != nil {
				a.records[j].preserve = k.preserve
			}
		}
		a.records[j].records = append(a.records[j].records, record)
	}
	rowClasses := make(map[junitOutcomeKey]int)
	for _, c := range cases {
		k := junitOutcomeKey{path: c.parent.ancestry}
		if outcomes {
			k.status = c.status
			if c.Failure != nil {
				k.failure, k.hasFailure = *c.Failure, true
			}
			if c.Error != nil {
				k.error, k.hasError = *c.Error, true
			}
		}
		i, ok := rowClasses[k]
		if !ok {
			i = len(a.rows)
			rowClasses[k] = i
			a.rows = append(a.rows, junitOutcomeClass{key: k})
		}
		a.rows[i].cases = append(a.rows[i].cases, c)
		a.rows[i].count++
	}
	if len(records) > len(cases) {
		a.rows = append(a.rows, junitOutcomeClass{key: junitOutcomeKey{omitted: true}, count: len(records) - len(cases)})
	}
	// Weighted structural degrees retain the uniquely identified single-case
	// correction rule, without mistaking a capacity-one chosen flow for proof.
	caseCounts := make(map[int]int)
	for _, row := range a.rows {
		if !row.key.omitted {
			caseCounts[row.key.path] += row.count
		}
	}
	byPath := make(map[int][]int)
	recordCounts := make(map[int]int)
	var optional []int
	for j, class := range a.records {
		if !class.finished {
			optional = append(optional, j)
		}
		for _, path := range class.paths {
			if caseCounts[path] != 0 {
				byPath[path] = append(byPath[path], j)
				recordCounts[path] += len(class.records)
			}
		}
	}
	for j := range a.records {
		class := &a.records[j]
		degree, solePath := 0, 0
		for _, path := range class.paths {
			if caseCounts[path] > 0 {
				degree += caseCounts[path]
				solePath = path
			}
		}
		if policy == nil && degree == 1 && recordCounts[solePath] == 1 {
			class.preserve = false
		}
	}
	source, sink := len(a.rows)+len(a.records), len(a.rows)+len(a.records)+1
	a.graph = make(junitFlow, sink+1)
	a.recordEdges = make([][]int, len(a.records))
	for i, row := range a.rows {
		a.graph.add(source, i, row.count)
		candidates := byPath[row.key.path]
		if row.key.omitted {
			candidates = optional
		}
		for _, j := range candidates {
			class := a.records[j]
			compatible := row.key.omitted || !outcomes || !class.preserve || class.status == row.key.status
			if policy != nil && policy.choice != nil && class.records[0] == policy.choice.record {
				compatible = compatible && row.key == policy.choice.row
			}
			if compatible {
				edge := a.graph.add(i, len(a.rows)+j, min(row.count, len(class.records)))
				a.recordEdges[j] = append(a.recordEdges[j], len(a.edges))
				a.edges = append(a.edges, junitClassEdge{row: i, record: j, edge: edge})
			}
		}
	}
	for j, class := range a.records {
		a.graph.add(len(a.rows)+j, sink, len(class.records))
	}
	if a.graph.max(source, sink) != len(records) {
		if outcomes {
			return nil, fmt.Errorf("ambiguous Bun JUnit outcomes for duplicate %q in %s: report conflicts with completed inspector results or live ancestry", key.name, key.file)
		}
		return nil, unresolved()
	}
	a.components = a.graph.components()
	return a, nil
}

func (a *junitAssignment) viable(edge junitClassEdge) bool {
	e := a.graph[edge.row][edge.edge]
	return e.initial > e.capacity || (e.capacity > 0 && a.components[edge.row] == a.components[len(a.rows)+edge.record])
}

func (a *junitAssignment) possible(record int) (map[int]bool, bool) {
	paths := make(map[int]bool)
	omitted := false
	for _, index := range a.recordEdges[record] {
		edge := a.edges[index]
		if !a.viable(edge) {
			continue
		}
		row := a.rows[edge.row]
		if row.key.omitted {
			omitted = true
		} else {
			paths[row.key.path] = true
		}
	}
	return paths, omitted
}

func (a *junitAssignment) assign(key declarationKey) error {
	possible := make([][]int, len(a.records))
	for _, edge := range a.edges {
		if a.viable(edge) {
			possible[edge.record] = append(possible[edge.record], edge.row)
		}
	}
	for j, rows := range possible {
		class := a.records[j]
		var target *junitOutcomeKey
		count, omitted := 0, false
		for _, i := range rows {
			row := &a.rows[i]
			if row.key.omitted {
				omitted = true
				continue
			}
			count += row.count
			if target != nil {
				if !class.preserve && target.status != row.key.status {
					return fmt.Errorf("ambiguous Bun JUnit outcomes for duplicate %q in %s: missing inspector terminals cannot identify the owning parent", key.name, key.file)
				}
				if target.failure != row.key.failure || target.error != row.key.error || target.hasFailure != row.key.hasFailure || target.hasError != row.key.hasError {
					if !class.preserve {
						return fmt.Errorf("ambiguous Bun JUnit failure detail for duplicate %q in %s", key.name, key.file)
					}
					a.records[j].ambiguousDetail = true
				}
			}
			target = &row.key
		}
		if omitted && count != 0 {
			return fmt.Errorf("unresolved Bun JUnit identity for %q in %s: report cannot identify omitted declarations", key.name, key.file)
		}
		a.records[j].ambiguousTime = count > 1
	}
	a.apply(nil, nil)
	return nil
}

// Apply a proved flow only after every declaration's outcome has been checked.
func (a *junitAssignment) apply(ambiguousTime, ambiguousDetail map[*testRecord]bool) {
	recordCursor := make([]int, len(a.records))
	rowCursor := make([]int, len(a.rows))
	for _, edge := range a.edges {
		e := a.graph[edge.row][edge.edge]
		count := e.initial - e.capacity
		row, class := &a.rows[edge.row], &a.records[edge.record]
		for range count {
			record := class.records[recordCursor[edge.record]]
			recordCursor[edge.record]++
			if row.key.omitted {
				continue
			}
			c := row.cases[rowCursor[edge.row]]
			rowCursor[edge.row]++
			c.record, c.preserve = record, class.preserve
			// Completed outcomes constrain ownership, but generic live failures
			// can still gain detail when every feasible row gives the same reason.
			c.enrich = class.preserve && record.failureFallback && !class.ambiguousDetail && !ambiguousDetail[record]
			if class.ambiguousTime || ambiguousTime[record] {
				c.Time = 0
			}
		}
	}
}

type junitFlowEdge struct {
	to, reverse, capacity, initial int
}

type junitFlow [][]junitFlowEdge

func (g junitFlow) add(from, to, capacity int) int {
	index := len(g[from])
	reverse := len(g[to])
	g[from] = append(g[from], junitFlowEdge{to: to, reverse: reverse, capacity: capacity, initial: capacity})
	g[to] = append(g[to], junitFlowEdge{to: from, reverse: index})
	return index
}

func (g junitFlow) max(source, sink int) int {
	total := 0
	for {
		level := make([]int, len(g))
		for i := range level {
			level[i] = -1
		}
		level[source] = 0
		queue := []int{source}
		for next := 0; next < len(queue); next++ {
			from := queue[next]
			for _, edge := range g[from] {
				if edge.capacity > 0 && level[edge.to] < 0 {
					level[edge.to] = level[from] + 1
					queue = append(queue, edge.to)
				}
			}
		}
		if level[sink] < 0 {
			return total
		}
		cursor := make([]int, len(g))
		var push func(int, int) int
		push = func(from, capacity int) int {
			if from == sink {
				return capacity
			}
			for cursor[from] < len(g[from]) {
				i := cursor[from]
				edge := g[from][i]
				if edge.capacity > 0 && level[edge.to] == level[from]+1 {
					sent := push(edge.to, min(capacity, edge.capacity))
					if sent > 0 {
						g[from][i].capacity -= sent
						g[edge.to][edge.reverse].capacity += sent
						return sent
					}
				}
				cursor[from]++
			}
			return 0
		}
		for {
			sent := push(source, int(^uint(0)>>1))
			if sent == 0 {
				break
			}
			total += sent
		}
	}
}

// Residual cycles characterize all feasible class exchanges, including edges
// unused by the chosen flow. Capacity compression does not lose permutations
// within a class: each member can receive every viable adjacent outcome.
func (g junitFlow) components() []int {
	indices, low := make([]int, len(g)), make([]int, len(g))
	onStack, components := make([]bool, len(g)), make([]int, len(g))
	var stack []int
	next, component := 0, 0
	var visit func(int)
	visit = func(from int) {
		next++
		indices[from], low[from] = next, next
		stack = append(stack, from)
		onStack[from] = true
		for _, edge := range g[from] {
			if edge.capacity == 0 {
				continue
			}
			if indices[edge.to] == 0 {
				visit(edge.to)
				low[from] = min(low[from], low[edge.to])
			} else if onStack[edge.to] {
				low[from] = min(low[from], indices[edge.to])
			}
		}
		if low[from] != indices[from] {
			return
		}
		for {
			last := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			onStack[last], components[last] = false, component
			if last == from {
				break
			}
		}
		component++
	}
	for from := range g {
		if indices[from] == 0 {
			visit(from)
		}
	}
	return components
}

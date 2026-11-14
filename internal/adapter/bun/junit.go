package bun

import (
	"encoding/xml"
	"fmt"
	"math"
	"path/filepath"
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
	root *testRecord
	path int
}

type junitCaseGroup struct {
	cases      []*reportCase
	records    []*testRecord
	paths      int
	equivalent bool
}

// Only declarations admitting multiple report paths connect ancestry buckets.
// Named A/B duplicates stay independent even when their file/name/line coincide;
// equivalent candidate sets need no graph even when several paths overlap.
func partitionJUnitCases(group []*reportCase, records []*testRecord, ancestry map[*testRecord]junitLineage, index *junitAncestryIndex) []junitCaseGroup {
	paths := make(map[int]int)
	for _, c := range group {
		if _, ok := paths[c.parent.ancestry]; !ok {
			paths[c.parent.ancestry] = len(paths)
		}
	}
	if len(paths) == 1 {
		return []junitCaseGroup{{cases: group, records: records, paths: 1, equivalent: true}}
	}
	parents := make([]int, len(paths))
	for i := range parents {
		parents[i] = i
	}
	root := func(i int) int {
		for parents[i] != i {
			parents[i] = parents[parents[i]]
			i = parents[i]
		}
		return i
	}
	recordPaths := make([]struct{ first, count int }, len(records))
	for i, record := range records {
		first := -1
		for _, path := range index.matching(ancestry[record].path) {
			bucket, ok := paths[path]
			if !ok {
				continue
			}
			recordPaths[i].count++
			if first < 0 {
				first = bucket
			} else {
				parents[root(bucket)] = root(first)
			}
		}
		recordPaths[i].first = first
	}
	groups := make([]junitCaseGroup, len(paths))
	for _, bucket := range paths {
		part := &groups[root(bucket)]
		part.paths++
		part.equivalent = true
	}
	for _, c := range group {
		part := &groups[root(paths[c.parent.ancestry])]
		part.cases = append(part.cases, c)
	}
	for i, record := range records {
		part := &groups[root(recordPaths[i].first)]
		part.records = append(part.records, record)
		if recordPaths[i].count != part.paths {
			part.equivalent = false
		}
	}
	return groups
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
		ancestry[record] = junitLineage{root, path}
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
	for key, allCases := range reported {
		allRecords := live[key]
		if len(allCases) > len(allRecords) {
			return fmt.Errorf("unresolved Bun JUnit identity for %q in %s: report has %d cases but inspector has %d matching declarations", key.name, key.file, len(allCases), len(allRecords))
		}
		for _, partition := range partitionJUnitCases(allCases, allRecords, ancestry, index) {
			group, records := partition.cases, partition.records
			if len(group) > len(records) {
				return fmt.Errorf("unresolved Bun JUnit identity for %q in %s: distinct live parents cannot own the reported cases", key.name, key.file)
			}
			if len(group) == 0 {
				continue
			}
			if len(group) < len(records) {
				var err error
				records, err = reportedJUnitSubset(key, partition, ancestry, index, p.terminal, activeByStable)
				if err != nil {
					return err
				}
				if partition.equivalent {
					if err := assignEquivalentJUnitCases(key, group, records, p.terminal, activeByStable); err != nil {
						return err
					}
					continue
				}
			}
			if len(group) == 1 {
				group[0].record = records[0]
				continue
			}
			if partition.equivalent {
				if err := assignEquivalentJUnitCases(key, group, records, p.terminal, activeByStable); err != nil {
					return err
				}
				continue
			}
			candidates := make([][]int, len(group))
			byPath := make(map[int][]int)
			for j, record := range records {
				for _, path := range index.matching(ancestry[record].path) {
					byPath[path] = append(byPath[path], j)
				}
			}
			for i, c := range group {
				candidates[i] = append([]int(nil), byPath[c.parent.ancestry]...)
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
			preserved := make([]bool, len(records))
			alternatives := make([]int, len(records))
			for j, record := range records {
				chosen := owners[j]
				previous, finished := p.terminal[record.stableID]
				preserved[j] = finished && activeByStable[record.stableID] == nil && !(degrees[j] == 1 && len(candidates[chosen]) == 1)
				if preserved[j] && previous.Status != group[chosen].status {
					return fmt.Errorf("ambiguous Bun JUnit outcomes for duplicate %q in %s", key.name, key.file)
				}
			}
			// Inspect each alternating edge once. Searching every row's entire
			// candidate list separately for each record is cubic for dense groups.
			for i, list := range candidates {
				for _, j := range list {
					chosen := owners[j]
					if preserved[j] || components[i] != components[chosen] {
						continue
					}
					alternatives[j]++
					target := group[chosen]
					if group[i].status != target.status {
						return fmt.Errorf("ambiguous Bun JUnit outcomes for duplicate %q in %s: missing inspector terminals cannot identify the owning parent", key.name, key.file)
					}
					if !sameJUnitFailure(group[i].Failure, target.Failure) || !sameJUnitFailure(group[i].Error, target.Error) {
						return fmt.Errorf("ambiguous Bun JUnit failure detail for duplicate %q in %s", key.name, key.file)
					}
				}
			}
			for j, record := range records {
				target := group[owners[j]]
				if alternatives[j] > 1 {
					target.Time = 0
				}
				target.record, target.preserve = record, preserved[j]
			}
		}
	}

	// A clean report may omit declarations excluded by .only or a name filter.
	// Prove every reported owner first, then mark only genuinely unexecuted
	// declarations skipped. An active/retried or completed case cannot be omitted.
	assigned := make(map[string]bool, len(cases))
	for _, c := range cases {
		assigned[c.record.stableID] = true
	}
	var omitted []*testRecord
	for _, record := range p.declarations {
		if record.kind != event.KindTest || record.stableID == "" || assigned[record.stableID] {
			continue
		}
		if _, finished := p.terminal[record.stableID]; finished || activeByStable[record.stableID] != nil {
			return fmt.Errorf("unresolved Bun JUnit identity for %q: report omits an executed inspector declaration", record.found.Name)
		}
		omitted = append(omitted, record)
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
				frame := failure.Frames[0]
				p.locs[id] = event.Location{File: frame.File, Line: frame.Line, Col: frame.Col}
			}
		}
		result := event.NodeFinished(id, c.status, int64(math.Round(c.Time*1000)), failure)
		p.terminal[id] = result
		p.emit(result)
	}
	for _, record := range omitted {
		result := event.NodeFinished(record.stableID, event.StatusSkip, 0, nil)
		p.terminal[record.stableID] = result
		p.emit(result)
	}
	return nil
}

// Omission is not another possible outcome for an executed declaration. For
// equivalent candidate sets, execution evidence must identify the entire subset;
// otherwise even identical report outcomes cannot identify which leaf ran.
// Constrained ancestries can additionally prove a subset through their paths.
func reportedJUnitSubset(key declarationKey, partition junitCaseGroup, ancestry map[*testRecord]junitLineage, index *junitAncestryIndex, terminal map[string]event.Event, active map[string]*execution) ([]*testRecord, error) {
	group, records := partition.cases, partition.records
	var executed []*testRecord
	var optional []int
	for j, record := range records {
		if _, finished := terminal[record.stableID]; finished || active[record.stableID] != nil {
			executed = append(executed, record)
		} else {
			optional = append(optional, j)
		}
	}
	unresolved := func() error {
		return fmt.Errorf("unresolved Bun JUnit identity for %q in %s: report cannot identify omitted declarations", key.name, key.file)
	}
	if len(executed) > len(group) {
		return nil, unresolved()
	}
	if len(executed) == len(group) {
		return executed, nil
	}
	if partition.equivalent {
		return nil, unresolved()
	}

	// Pad to a perfect matching with omission rows. All omission rows share
	// their candidate slice; none may own a started or completed declaration.
	// Alternating components then prove whether any declaration can exchange
	// a real case for an omission, without enumerating possible subsets.
	candidates := make([][]int, len(records))
	for i, c := range group {
		for j, record := range records {
			previous, finished := terminal[record.stableID]
			if finished && active[record.stableID] == nil && previous.Status != c.status {
				continue
			}
			if slices.Contains(index.matching(ancestry[record].path), c.parent.ancestry) {
				candidates[i] = append(candidates[i], j)
			}
		}
	}
	for i := len(group); i < len(candidates); i++ {
		candidates[i] = optional
	}
	owners, ok := matchJUnitCases(candidates, len(records))
	if !ok {
		return nil, unresolved()
	}
	components := junitAssignmentComponents(candidates, owners)
	realComponents := make(map[int]bool)
	for i := range group {
		realComponents[components[i]] = true
	}
	for i := len(group); i < len(candidates); i++ {
		if realComponents[components[i]] {
			return nil, unresolved()
		}
	}
	selected := make([]*testRecord, 0, len(group))
	for j, owner := range owners {
		if owner < len(group) {
			selected = append(selected, records[j])
		}
	}
	return selected, nil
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
	root, err := absolutePath(root)
	if err != nil {
		return "", err
	}
	_, abs, err := fileIdentity(root, joinPath(root, file))
	return abs, err
}

// Each record must own exactly one report case. Declaration order cannot prove
// ownership: native JUnit emits in completion order and merges suite names.
func matchJUnitCases(candidates [][]int, count int) ([]int, bool) {
	owners := make([]int, count)
	for i := range owners {
		owners[i] = -1
	}
	assigned := make([]bool, len(candidates))
	distance := make([]int, len(candidates))
	cursor := make([]int, len(candidates))
	queue := make([]int, 0, len(candidates))
	matched := 0
	for matched < len(candidates) {
		queue = queue[:0]
		for row := range candidates {
			distance[row] = -1
			cursor[row] = 0
			if !assigned[row] {
				distance[row] = 0
				queue = append(queue, row)
			}
		}
		// Hopcroft-Karp augments only along shortest alternating paths in
		// each phase. Dense, nearly equivalent groups must not repeatedly
		// rematch all their earlier rows through recursive full-list scans.
		shortest := len(candidates) + 1
		for next := 0; next < len(queue); next++ {
			row := queue[next]
			if distance[row] >= shortest {
				continue
			}
			for _, record := range candidates[row] {
				owner := owners[record]
				if owner < 0 {
					shortest = distance[row] + 1
				} else if distance[owner] < 0 {
					distance[owner] = distance[row] + 1
					queue = append(queue, owner)
				}
			}
		}
		if shortest > len(candidates) {
			return nil, false
		}
		var assign func(int) bool
		assign = func(row int) bool {
			for cursor[row] < len(candidates[row]) {
				record := candidates[row][cursor[row]]
				cursor[row]++
				owner := owners[record]
				if owner < 0 {
					if distance[row]+1 != shortest {
						continue
					}
				} else if distance[owner] != distance[row]+1 || !assign(owner) {
					continue
				}
				owners[record] = row
				assigned[row] = true
				return true
			}
			distance[row] = -1
			return false
		}
		for row := range candidates {
			if !assigned[row] && assign(row) {
				matched++
			}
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

// When every declaration admits every report path, status queues prove outcomes
// in linear space and time. This includes ordinary test.each duplicates and
// equivalent optional-unnamed ancestries; a graph adds no identity information.
func assignEquivalentJUnitCases(key declarationKey, group []*reportCase, records []*testRecord, terminal map[string]event.Event, active map[string]*execution) error {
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

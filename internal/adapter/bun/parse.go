package bun

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

type foundRecord struct {
	ID       int    `json:"id"`
	URL      string `json:"url"`
	ScriptID string `json:"scriptId"`
	Line     int    `json:"line"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	ParentID int    `json:"parentId"`
}

type testRecord struct {
	found           *foundRecord
	stableID        string
	kind            event.Kind
	runnable        string // Native entrypoint, independent of the declaration source.
	location        *event.Location
	occurrence      int
	children        []*testRecord // Declarations waiting for this parent's identity.
	pending         []transition
	pass            int
	resultKey       string // Repeated executions retain distinct report outcomes.
	superseded      bool
	failureFallback bool // The live failure has no lifecycle error detail.
}

func (record *testRecord) resultID() string {
	if record.resultKey != "" {
		return record.resultKey
	}
	return record.stableID
}

type entrypointState struct {
	pass     int
	complete bool
}

type execution struct {
	start   time.Time
	details []event.Failure
}

type transition struct {
	start     bool
	at        time.Time
	status    event.Status
	execution *execution
}

type occurrenceKey struct {
	owner    string
	parentID int
	kind     event.Kind
	name     string
	line     int
}

type sourceIdentity struct {
	id, path string
}

// runParser belongs to one run and is used only by the transport coordinator.
// Numeric inspector IDs never escape this parser into the persistent test tree.
type runParser struct {
	root             string
	emit             adapter.Emit
	locs             map[string]event.Location
	files            map[string]string
	failed           bool
	hadDiagnostic    bool
	diagnostics      []string
	diagnosticFrames []event.Frame
	scripts          map[string]string
	fileIDs          map[string]string
	sources          map[string]sourceIdentity
	scriptWaiters    map[string][]*testRecord
	occurrences      map[occurrenceKey]int
	ready            []*testRecord
	currentFile      string
	currentPass      int
	entrypoints      map[string]entrypointState
	teardownComplete bool
	ownerPrefix      string
	flush            func(int) error
	records          map[int]*testRecord
	declarations     []*testRecord
	active           map[int]*execution
	discovered       map[string]*testRecord
	terminal         map[string]event.Event
}

func newRunParser(root string, emit adapter.Emit) *runParser {
	return &runParser{
		root: root, emit: emit,
		locs: make(map[string]event.Location), files: make(map[string]string),
		scripts: make(map[string]string), records: make(map[int]*testRecord),
		fileIDs: make(map[string]string),
		sources: make(map[string]sourceIdentity), scriptWaiters: make(map[string][]*testRecord),
		occurrences: make(map[occurrenceKey]int),
		active:      make(map[int]*execution), discovered: make(map[string]*testRecord),
		entrypoints: make(map[string]entrypointState),
		terminal:    make(map[string]event.Event),
	}
}

func (p *runParser) handle(data []byte, now time.Time) error {
	var envelope struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Error  json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return fmt.Errorf("decode Bun inspector message: %w", err)
	}
	if len(envelope.Error) > 0 && !bytes.Equal(bytes.TrimSpace(envelope.Error), []byte("null")) {
		return fmt.Errorf("Bun inspector error: %s", envelope.Error)
	}
	switch envelope.Method {
	case "Debugger.didSampleProbe":
		var params struct {
			Sample struct {
				ProbeID int `json:"probeId"`
				Payload struct {
					Type  string `json:"type"`
					Value string `json:"value"`
				} `json:"payload"`
			} `json:"sample"`
		}
		if err := decodeParams(envelope.Params, &params); err != nil {
			return fmt.Errorf("Debugger.didSampleProbe: %w", err)
		}
		if params.Sample.ProbeID != entrypointProbeID || p.ownerPrefix == "" {
			return nil
		}
		text := params.Sample.Payload.Value
		if params.Sample.Payload.Type != "string" || !strings.HasPrefix(text, p.ownerPrefix) {
			return fmt.Errorf("invalid Bun entrypoint probe")
		}
		var file string
		if err := json.Unmarshal([]byte(strings.TrimPrefix(text, p.ownerPrefix)), &file); err != nil {
			return fmt.Errorf("Bun entrypoint metadata: %w", err)
		}
		// NUL cannot begin a file path; these nonce-prefixed control records
		// acknowledge native hook barriers on the same ordered inspector socket.
		if strings.HasPrefix(file, "\x00") {
			id, err := strconv.Atoi(file[1:])
			if err != nil || id <= 0 || p.flush == nil {
				return fmt.Errorf("invalid Bun inspector flush: %q", file)
			}
			return p.flush(id)
		}
		if strings.HasPrefix(file, "\x01") {
			source, err := p.source(file[1:])
			if err != nil {
				return err
			}
			state, known := p.entrypoints[source.path]
			if !known {
				return fmt.Errorf("Bun completed an unknown entrypoint: %q", file[1:])
			}
			state.complete = true
			p.entrypoints[source.path] = state
			return nil
		}
		if file == "\x02" {
			p.teardownComplete = true
			return nil
		}
		return p.beginFile(file)
	case "Debugger.scriptParsed":
		var script struct {
			ID  string `json:"scriptId"`
			URL string `json:"url"`
		}
		if err := decodeParams(envelope.Params, &script); err != nil {
			return fmt.Errorf("Debugger.scriptParsed: %w", err)
		}
		if script.ID == "" {
			return fmt.Errorf("Debugger.scriptParsed: missing scriptId")
		}
		p.scripts[script.ID] = script.URL
		p.ready = append(p.ready, p.scriptWaiters[script.ID]...)
		delete(p.scriptWaiters, script.ID)
		return p.resolve()
	case "TestReporter.found":
		var found foundRecord
		if err := decodeParams(envelope.Params, &found); err != nil {
			return fmt.Errorf("TestReporter.found: %w", err)
		}
		if found.ID <= 0 || found.Line < 0 || found.ParentID < 0 || found.ParentID == found.ID || (found.Type != "" && found.Type != "test" && found.Type != "describe") {
			return fmt.Errorf("TestReporter.found: invalid test declaration")
		}
		record := p.record(found.ID)
		if record.found != nil {
			return fmt.Errorf("TestReporter.found: duplicate id %d", found.ID)
		}
		record.found = &found
		record.runnable = p.currentFile
		record.pass = p.currentPass
		record.kind = event.KindTest
		if found.Type == "describe" {
			record.kind = event.KindSuite
			delete(p.active, found.ID)
		}
		key := occurrenceKey{parentID: found.ParentID, kind: record.kind, name: found.Name, line: found.Line}
		if found.ParentID == 0 {
			key.owner = record.runnable
		}
		p.occurrences[key]++
		record.occurrence = p.occurrences[key]
		p.declarations = append(p.declarations, record)
		p.ready = append(p.ready, record)
		return p.resolve()
	case "TestReporter.start", "TestReporter.end":
		var params struct {
			ID     int    `json:"id"`
			Status string `json:"status"`
		}
		if err := decodeParams(envelope.Params, &params); err != nil {
			return fmt.Errorf("%s: %w", envelope.Method, err)
		}
		if params.ID <= 0 {
			return fmt.Errorf("%s: invalid test id", envelope.Method)
		}
		record := p.record(params.ID)
		action := transition{at: now, start: envelope.Method == "TestReporter.start"}
		if action.start {
			action.execution = &execution{start: now}
			if record.kind != event.KindSuite {
				p.active[params.ID] = action.execution
			}
		} else {
			var err error
			action.status, err = resultStatus(params.Status)
			if err != nil {
				return err
			}
			action.execution = p.active[params.ID]
			delete(p.active, params.ID)
		}
		if record.stableID == "" {
			record.pending = append(record.pending, action)
		} else {
			p.apply(record, action)
		}
	case "LifecycleReporter.error":
		failure, err := p.errorDetail(envelope.Params)
		if err != nil {
			return err
		}
		if len(p.active) == 0 {
			if failure.Message == "" {
				failure.Message = "Bun error outside a running test"
			}
			p.diagnosticFailure(failure)
			return nil
		}
		if len(p.active) > 1 {
			const prefix = "Concurrent Bun error context (the inspector does not identify the owning test):\n"
			var context strings.Builder
			size := len(prefix) + len(failure.Message)
			for _, frame := range failure.Frames {
				size += len(frame.File) + 48 // Frame punctuation and two decimal coordinates.
			}
			context.Grow(size)
			context.WriteString(prefix)
			context.WriteString(failure.Message)
			var digits [20]byte
			for _, frame := range failure.Frames {
				context.WriteString("\n  at ")
				context.WriteString(frame.File)
				context.WriteByte(':')
				context.Write(strconv.AppendInt(digits[:0], int64(frame.Line), 10))
				context.WriteByte(':')
				context.Write(strconv.AppendInt(digits[:0], int64(frame.Col), 10))
			}
			failure.Message = context.String()
			// Frames drive both editor navigation and Locate. Ambiguous frames
			// remain labeled text context, never authoritative source targets.
			failure.Frames = nil
		}
		for _, active := range p.active {
			active.details = append(active.details, failure)
		}
	}
	return nil
}

func decodeParams(data json.RawMessage, target any) error {
	if len(data) == 0 || bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return fmt.Errorf("missing params")
	}
	return json.Unmarshal(data, target)
}

func (p *runParser) record(id int) *testRecord {
	if record := p.records[id]; record != nil {
		return record
	}
	record := &testRecord{}
	p.records[id] = record
	return record
}

// recordFile distinguishes a pending script mapping from a known source that
// has no local location. Virtual URLs must not become project-relative paths.
func (p *runParser) recordFile(record *testRecord) (string, bool, error) {
	path := record.found.URL
	if path == "" && record.found.ScriptID != "" {
		var known bool
		path, known = p.scripts[record.found.ScriptID]
		if !known {
			p.scriptWaiters[record.found.ScriptID] = append(p.scriptWaiters[record.found.ScriptID], record)
			return "", true, nil
		}
	}
	if !localSource(path) {
		return "", false, nil
	}
	source, err := p.source(path)
	return source.path, false, err
}

// Source normalization can touch the filesystem; declarations from one script
// share its cached identity rather than repeating that work for every test.
func (p *runParser) source(path string) (sourceIdentity, error) {
	if source, ok := p.sources[path]; ok {
		return source, nil
	}
	id, abs, err := fileIdentity(p.root, path)
	if err != nil {
		return sourceIdentity{}, err
	}
	source := sourceIdentity{id: id, path: abs}
	p.sources[path] = source
	return source, nil
}

// beginFile is delivered on the inspector socket before declarations from that
// entrypoint. Capture ownership at found-time, even if its script/parent is late.
func (p *runParser) beginFile(file string) error {
	if !filepath.IsAbs(file) {
		return fmt.Errorf("Bun entrypoint is not an absolute path: %q", file)
	}
	source, err := p.source(file)
	if err != nil {
		return err
	}
	p.fileIDs[source.path] = source.id
	p.currentFile = source.path
	state, repeated := p.entrypoints[source.path]
	if repeated {
		state.pass++
	}
	state.complete = false
	p.entrypoints[source.path] = state
	p.currentPass = state.pass
	p.teardownComplete = false
	clear(p.occurrences)
	return nil
}

// Resolve only newly-ready records. Each declaration waits on its script and
// parent at most once; occurrence numbers were reserved in declaration order.
func (p *runParser) resolve() error {
	for index := 0; index < len(p.ready); index++ {
		record := p.ready[index]
		found := record.found
		abs, pending, err := p.recordFile(record)
		if err != nil {
			return fmt.Errorf("TestReporter.found: %w", err)
		}
		if pending {
			continue
		}
		var parentID string
		if found.ParentID == 0 {
			parentID = p.fileIDs[record.runnable]
			if parentID == "" {
				continue // Ownership is captured at declaration time, never guessed.
			}
		} else {
			parent := p.record(found.ParentID)
			if parent.stableID == "" {
				parent.children = append(parent.children, record)
				continue
			}
			if parent.kind != event.KindSuite {
				return fmt.Errorf("TestReporter.found: parent %d is not a describe", found.ParentID)
			}
			parentID = parent.stableID
		}
		record.stableID = childIdentity(parentID, string(record.kind), found.Name, found.Line, record.occurrence)
		if record.pass > 0 {
			record.resultKey = record.stableID + "\x00" + strconv.Itoa(record.pass)
		}
		if abs != "" {
			record.location = &event.Location{File: abs, Line: found.Line}
		}
		if record.kind == event.KindTest {
			p.publish(record)
		}
		for _, action := range record.pending {
			p.apply(record, action)
		}
		record.pending = nil
		p.ready = append(p.ready, record.children...)
		record.children = nil
	}
	clear(p.ready)
	p.ready = p.ready[:0]
	return nil
}

// A describe is structural metadata, not a runnable leaf. Keep its identity
// without publishing it until a real test needs the complete ancestor chain.
func (p *runParser) publish(record *testRecord) {
	if previous, published := p.discovered[record.stableID]; published {
		if previous == nil || previous == record {
			return
		}
		if previous.pass > record.pass {
			record.superseded = true
			return
		}
		// Rediscover the newest declaration and its ancestors without resetting
		// their completed state; the engine upserts source metadata in place.
		previous.superseded = true
	}
	parentID := p.fileIDs[record.runnable]
	if record.found.ParentID > 0 {
		parent := p.records[record.found.ParentID]
		p.publish(parent)
		parentID = parent.stableID
	} else if _, published := p.discovered[parentID]; !published {
		p.ensure(parentID, "", fileDisplayName(parentID), event.KindFile, &event.Location{File: record.runnable})
	}
	p.ensure(record.stableID, parentID, record.found.Name, record.kind, record.location)
	p.discovered[record.stableID] = record
}

func (p *runParser) ensure(id, parent, name string, kind event.Kind, loc *event.Location) {
	p.discovered[id] = nil
	if loc != nil {
		p.locs[id] = *loc
	} else {
		delete(p.locs, id)
	}
	if parent == "" {
		p.files[id] = loc.File
	} else {
		p.files[id] = p.files[parent]
	}
	// A source-less declaration replaces metadata from earlier runs. A nil
	// discovery location would instead preserve the engine's previous source.
	if loc == nil {
		loc = &event.Location{}
	}
	p.emit(event.NodeDiscovered(id, parent, name, kind, loc))
}

func (p *runParser) apply(record *testRecord, action transition) {
	if record.kind != event.KindTest {
		return
	}
	id := record.stableID
	if action.start {
		if record.superseded {
			return
		}
		if record.location != nil {
			p.locs[id] = *record.location
		} else {
			delete(p.locs, id)
		}
		p.emit(event.NodeStarted(id))
		return
	}
	var duration int64
	if action.execution != nil {
		duration = action.at.Sub(action.execution.start).Round(time.Millisecond).Milliseconds()
		if duration < 0 {
			duration = 0
		}
	}
	record.failureFallback = false
	var failure *event.Failure
	if action.status == event.StatusFail || action.status == event.StatusError {
		p.failed = true
		fallback := "Bun test failed"
		if action.status == event.StatusError {
			fallback = "Bun test timed out"
		}
		failure = executionFailure(action.execution, fallback)
		record.failureFallback = action.execution == nil || len(action.execution.details) == 0
		if !record.superseded && len(failure.Frames) > 0 {
			frame := failure.Frames[0]
			p.locs[id] = event.Location{File: frame.File, Line: frame.Line, Col: frame.Col}
		}
	}
	result := event.NodeFinished(id, action.status, duration, failure)
	p.complete(record, result)
}

func (p *runParser) complete(record *testRecord, result event.Event) {
	p.terminal[record.resultID()] = result
	if !record.superseded {
		p.emit(result)
	}
}

func executionFailure(active *execution, fallback string) *event.Failure {
	failure := &event.Failure{}
	if active != nil {
		for _, detail := range active.details {
			if failure.Message != "" {
				failure.Message += "\n\n"
			}
			failure.Message += detail.Message
			failure.Frames = append(failure.Frames, detail.Frames...)
		}
	}
	if failure.Message == "" {
		failure.Message = fallback
	}
	return failure
}

func resultStatus(status string) (event.Status, error) {
	switch status {
	case "pass":
		return event.StatusPass, nil
	case "fail":
		return event.StatusFail, nil
	case "timeout":
		return event.StatusError, nil
	case "skip", "todo", "skipped_because_label":
		return event.StatusSkip, nil
	default:
		return "", fmt.Errorf("TestReporter.end: unknown status %q", status)
	}
}

func localSource(path string) bool {
	fileScheme := len(path) >= len("file:") && strings.EqualFold(path[:len("file:")], "file:")
	if fileScheme && strings.HasPrefix(path[len("file:"):], "//") {
		authority := path[len("file://"):]
		if end := strings.IndexAny(authority, "/?#"); end >= 0 {
			authority = authority[:end]
		}
		// Remote sources have no local navigation target. Leave local URLs
		// for fileIdentity to decode and validate, without parsing them twice.
		if authority != "" && !strings.EqualFold(authority, "localhost") {
			return false
		}
	}
	return path != "" && (filepath.IsAbs(path) || !strings.Contains(path, ":") || fileScheme)
}

func (p *runParser) errorDetail(params json.RawMessage) (event.Failure, error) {
	var detail struct {
		Name        *string  `json:"name"`
		Message     *string  `json:"message"`
		URLs        []string `json:"urls"`
		LineColumns []int    `json:"lineColumns"`
		SourceLines []string `json:"sourceLines"`
	}
	if err := decodeParams(params, &detail); err != nil {
		return event.Failure{}, fmt.Errorf("LifecycleReporter.error: %w", err)
	}
	if (detail.Name == nil && detail.Message == nil) || len(detail.LineColumns) != 2*len(detail.URLs) {
		return event.Failure{}, fmt.Errorf("LifecycleReporter.error: invalid error detail")
	}
	var failure event.Failure
	if detail.Name != nil {
		failure.Message = strings.TrimSpace(*detail.Name)
	}
	if detail.Message != nil {
		if message := strings.TrimSpace(*detail.Message); message != "" {
			if failure.Message != "" {
				failure.Message += ": "
			}
			failure.Message += message
		}
	}
	// Bun sends the failing line first, followed by its preceding source lines.
	for i := len(detail.SourceLines) - 1; i >= 0; i-- {
		source := detail.SourceLines[i]
		if strings.TrimSpace(source) != "" {
			failure.Message += "\n" + source
		}
	}
	for index, path := range detail.URLs {
		line, col := detail.LineColumns[2*index], detail.LineColumns[2*index+1]
		if line < 0 || col < 0 {
			return event.Failure{}, fmt.Errorf("LifecycleReporter.error: negative source coordinates")
		}
		if !localSource(path) {
			continue
		}
		_, abs, err := fileIdentity(p.root, path)
		if err != nil {
			return event.Failure{}, fmt.Errorf("LifecycleReporter.error: %w", err)
		}
		if strings.Contains("/"+filepath.ToSlash(abs)+"/", "/node_modules/") {
			continue
		}
		failure.Frames = append(failure.Frames, event.Frame{File: abs, Line: line, Col: col})
	}
	return failure, nil
}

func (p *runParser) diagnostic(message string) {
	p.diagnosticFailure(event.Failure{Message: message})
}

func (p *runParser) diagnosticFailure(failure event.Failure) {
	var loc *event.Location
	newLocation := false
	if cached, ok := p.locs[runtimeID]; ok {
		loc = &cached
	} else {
		for _, frame := range failure.Frames {
			if frame.Line > 0 {
				loc = &event.Location{File: frame.File, Line: frame.Line, Col: frame.Col}
				p.locs[runtimeID] = *loc
				newLocation = true
				break
			}
		}
	}
	// A later lifecycle error may supply source metadata after a message-only
	// infrastructure diagnostic. Refresh metadata without replacing its result.
	if !p.hadDiagnostic || newLocation {
		if loc == nil {
			// Nil rediscovery preserves existing metadata in the engine. An
			// explicit empty location clears a prior run's diagnostic source.
			loc = &event.Location{}
		}
		p.discovered[runtimeID] = nil
		p.emit(event.NodeDiscovered(runtimeID, "", "Bun runtime", event.KindTest, loc))
		p.hadDiagnostic = true
	}
	p.diagnostics = append(p.diagnostics, failure.Message)
	p.diagnosticFrames = append(p.diagnosticFrames, failure.Frames...)
	p.failed = true
	p.emit(event.NodeFinished(runtimeID, event.StatusError, 0, &event.Failure{
		Message: strings.Join(p.diagnostics, "\n\n"),
		Frames:  p.diagnosticFrames,
	}))
}

func (p *runParser) unresolved() bool {
	for _, record := range p.records {
		if record.stableID == "" {
			return true
		}
	}
	return false
}

func (p *runParser) running() bool { return len(p.active) > 0 }

// finish never changes completed tests, and cancellation does not manufacture
// an assertion failure. The transport separately emits infrastructure detail.
func (p *runParser) finish(status event.Status, message string) {
	for _, record := range p.declarations {
		if record.kind != event.KindTest || record.stableID == "" || record.superseded {
			continue
		}
		if _, ok := p.active[record.found.ID]; !ok {
			continue
		}
		var failure *event.Failure
		if status == event.StatusError || status == event.StatusFail {
			failure = &event.Failure{Message: message}
			p.failed = true
		}
		p.emit(event.NodeFinished(record.stableID, status, 0, failure))
	}
	clear(p.active)
}

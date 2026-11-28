package bun

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

const compatibilityMessage = "Bun inspector test reporting is unavailable; use Bun 1.3.5 or newer."

type inspectorEvent struct {
	stream event.Stream
	data   []byte
	err    error
	kind   string
}

type inspectorRequest struct {
	ID     int    `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

type outputSink struct {
	ctx    context.Context
	events chan<- inspectorEvent
	stream event.Stream
}

func (w outputSink) Write(p []byte) (int, error) {
	e := inspectorEvent{kind: "output", stream: w.stream, data: append([]byte(nil), p...)}
	select {
	case w.events <- e:
		return len(p), nil
	case <-w.ctx.Done():
		return 0, w.ctx.Err()
	}
}

type inspectorRun struct {
	parser       *runParser
	emit         adapter.Emit
	events       chan inspectorEvent
	conn         *websocket.Conn
	ioCtx        context.Context
	stopIO       context.CancelFunc
	cancel       context.CancelFunc
	readers      sync.WaitGroup
	outputPipes  [2]*os.File
	outputOpen   int
	waitSeen     bool
	waitErr      error
	socketClosed bool
	stderr       string
	line         string
	endpoint     string
	observerPath string
	nextRequest  int
}

// Run streams native inspector results. Selected leaves and suites rerun their
// containing files, matching Vitest; no exact test-name filtering is claimed.
func (a *Adapter) Run(ctx context.Context, dir string, sel adapter.Selection, emit adapter.Emit) error {
	p := newRunParser(dir, emit)
	p.ownerPrefix = "__tt_bun_owner_" + rand.Text() + ":"
	a.mu.RLock()
	hadDiagnostic := a.diagnostic
	a.mu.RUnlock()
	if hadDiagnostic {
		emit(event.NodeFinished(runtimeID, event.StatusSkip, 0, nil))
	}
	defer func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		for id := range p.discovered {
			if loc, ok := p.locs[id]; ok {
				a.locs[id] = loc
			} else {
				delete(a.locs, id)
			}
		}
		for id, file := range p.files {
			a.files[id] = file
		}
		if p.hadDiagnostic {
			a.diagnostic = true
		}
	}()
	report := func(err error) error {
		if ctx.Err() != nil {
			p.finish(event.StatusSkip, "")
			return ctx.Err()
		}
		p.finish(event.StatusError, err.Error())
		p.diagnostic(err.Error())
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	reportDir, err := os.MkdirTemp("", "tt-bun-report-*")
	if err != nil {
		return report(fmt.Errorf("creating Bun report directory: %w", err))
	}
	defer func() { _ = os.RemoveAll(reportDir) }()
	args := []string{"test", "--inspect-wait=127.0.0.1:0"}
	if len(sel.NodeIDs) > 0 {
		seen := map[string]bool{}
		diagnosticOnly := true
		a.mu.RLock()
		for _, id := range sel.NodeIDs {
			if id == runtimeID {
				continue
			}
			diagnosticOnly = false
			if file, ok := a.files[id]; ok && !seen[file] {
				seen[file] = true
				args = append(args, file)
			}
		}
		a.mu.RUnlock()
		if !diagnosticOnly && len(args) == 2 {
			return report(errors.New("bun selection contains no known test files"))
		}
		if err := a.resolveEntrypoints(ctx, dir, args[2:], reportDir); err != nil {
			return report(fmt.Errorf("resolving Bun selection entrypoints: %w", err))
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	reportPath := filepath.Join(reportDir, "results.xml")
	observerPath, err := writeEntrypointObserver(reportDir, p.ownerPrefix)
	if err != nil {
		return report(fmt.Errorf("creating Bun entrypoint observer: %w", err))
	}
	args = append(args, "--reporter=junit", "--reporter-outfile="+reportPath, "--preload="+observerPath)
	childCtx, cancel := context.WithCancel(ctx)
	ioCtx, stopIO := context.WithCancel(context.Background())
	r := &inspectorRun{parser: p, emit: emit, events: make(chan inspectorEvent, 256), ioCtx: ioCtx, stopIO: stopIO, cancel: cancel, observerPath: observerPath}
	cmd := exec.CommandContext(childCtx, "bun", args...)
	cmd.Dir = dir
	if err := r.start(cmd); err != nil {
		cancel()
		stopIO()
		if errors.Is(err, exec.ErrNotFound) {
			return report(fmt.Errorf("bun is not available on PATH; install Bun to run native tests. %w", err))
		}
		return report(fmt.Errorf("starting Bun: %w", err))
	}
	defer r.close()
	startup, stopStartup := context.WithTimeout(ctx, 10*time.Second)
	defer stopStartup()
	if err := r.initialize(startup); err != nil {
		if ctx.Err() != nil {
			return report(ctx.Err())
		}
		return report(fmt.Errorf("%s %w%s", compatibilityMessage, err, r.stderrDetail()))
	}
	stopStartup()
	if err := r.run(ctx); err != nil {
		return report(err)
	}
	if ctx.Err() != nil {
		return report(ctx.Err())
	}
	data, err := os.ReadFile(reportPath)
	if err != nil {
		if !r.missingReportAllowed(err) {
			return report(fmt.Errorf("reading Bun final report: %w%s", err, r.stderrDetail()))
		}
		// Successful focus can exclude every declared test. Reconcile the empty
		// result normally so those declarations become skipped, not pending.
		data = []byte("<testsuites/>")
	}
	if err := p.reconcile(data); err != nil {
		return report(fmt.Errorf("reconciling Bun final report: %w%s", err, r.stderrDetail()))
	}
	if p.unresolved() || p.running() {
		var incomplete []string
		for id, record := range p.records {
			if record.stableID == "" {
				incomplete = append(incomplete, fmt.Sprintf("unresolved protocol ID %d", id))
			}
			if _, active := p.active[id]; active {
				incomplete = append(incomplete, fmt.Sprintf("unfinished %s", record.stableID))
			}
		}
		return report(fmt.Errorf("bun inspector left unresolved or unfinished tests (%s)%s", strings.Join(incomplete, ", "), r.stderrDetail()))
	}
	if p.hadDiagnostic {
		return errors.New(strings.Join(p.diagnostics, "\n\n"))
	}
	if r.waitErr != nil && !p.failed {
		return report(fmt.Errorf("bun exited without a reported test failure: %w%s", r.waitErr, r.stderrDetail()))
	}
	return nil
}

func (r *inspectorRun) start(cmd *exec.Cmd) error {
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if key != "BUN_INSPECT" && key != "BUN_INSPECT_NOTIFY" && key != "FORCE_COLOR" && key != "NO_COLOR" {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "NO_COLOR=1")
	// Own the read ends rather than using StdoutPipe (whose ends Wait closes)
	// or writer sinks (whose copy goroutines Wait joins). Native process exit
	// must remain observable while unref descendants retain inherited writers.
	streams := [...]event.Stream{event.StreamStdout, event.StreamStderr}
	var childPipes [2]*os.File
	for i, stream := range streams {
		reader, writer, err := os.Pipe()
		if err != nil {
			for _, pipe := range childPipes {
				if pipe != nil {
					_ = pipe.Close()
				}
			}
			r.closeOutput()
			return fmt.Errorf("creating Bun output pipe: %w", err)
		}
		r.outputPipes[i] = reader
		childPipes[i] = writer
		if stream == event.StreamStdout {
			cmd.Stdout = writer
		} else {
			cmd.Stderr = writer
		}
	}
	err := cmd.Start()
	for _, pipe := range childPipes {
		_ = pipe.Close()
	}
	if err != nil {
		r.closeOutput()
		return err
	}
	r.outputOpen = len(r.outputPipes)
	for i, pipe := range r.outputPipes {
		stream := streams[i]
		r.readers.Add(1)
		go func() {
			defer r.readers.Done()
			_, err := io.Copy(outputSink{r.ioCtx, r.events, stream}, pipe)
			_ = pipe.Close()
			r.send(inspectorEvent{kind: "output-closed", err: err})
		}()
	}
	r.readers.Add(1)
	go func() {
		defer r.readers.Done()
		err := cmd.Wait()
		r.send(inspectorEvent{kind: "wait", err: err})
	}()
	return nil
}

// Bun omits JUnit for successful runs that execute no tests, including empty
// focused describes. Completion after both file-local and global teardown, and
// a resumed inspector flush, distinguishes these from premature process exits.
func (r *inspectorRun) missingReportAllowed(err error) bool {
	p := r.parser
	if !errors.Is(err, os.ErrNotExist) || !r.waitSeen || r.waitErr != nil || !p.teardownComplete || p.hadDiagnostic || p.running() || p.unresolved() {
		return false
	}
	for _, state := range p.entrypoints {
		if !state.complete {
			return false
		}
	}
	return len(p.terminal) == 0
}

func (r *inspectorRun) send(e inspectorEvent) {
	select {
	case r.events <- e:
	case <-r.ioCtx.Done():
	}
}
func (r *inspectorRun) stderrDetail() string {
	if strings.TrimSpace(r.stderr) == "" {
		return ""
	}
	return "\n" + strings.TrimSpace(r.stderr)
}

func (r *inspectorRun) consume(e inspectorEvent) error {
	switch e.kind {
	case "wait":
		r.waitSeen = true
		r.waitErr = e.err
	case "output-closed":
		r.outputOpen--
		if e.err != nil && !errors.Is(e.err, os.ErrClosed) {
			return fmt.Errorf("reading Bun output: %w", e.err)
		}
	case "socket":
		r.socketClosed = true
		return e.err
	case "message":
		return r.parser.handle(e.data, time.Now())
	case "output":
		text := string(e.data)
		r.emit(event.Output("", e.stream, text))
		if e.stream == event.StreamStderr {
			r.stderr += text
			if len(r.stderr) > 64<<10 {
				r.stderr = r.stderr[len(r.stderr)-(64<<10):]
			}
			r.line += text
			for {
				line, rest, ok := strings.Cut(r.line, "\n")
				if !ok {
					break
				}
				r.line = rest
				line = strings.TrimSpace(line)
				if r.endpoint == "" && strings.HasPrefix(line, "ws:") {
					u, err := url.Parse(line)
					if err != nil || u.Scheme != "ws" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.Port() == "0" {
						return fmt.Errorf("invalid Bun inspector endpoint %q", line)
					}
					r.endpoint = line
				}
			}
			if len(r.line) > 64<<10 {
				r.line = r.line[len(r.line)-(64<<10):]
			}
		}
	}
	return nil
}

func (r *inspectorRun) initialize(ctx context.Context) error {
	for r.endpoint == "" {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case e := <-r.events:
			if err := r.consume(e); err != nil {
				return err
			}
			if r.waitSeen {
				return fmt.Errorf("bun exited before advertising its inspector: %v", r.waitErr)
			}
		}
	}
	conn, _, err := websocket.Dial(ctx, r.endpoint, nil)
	if err != nil {
		return err
	}
	r.conn = conn
	conn.SetReadLimit(16 << 20)
	r.readers.Add(1)
	go func() {
		defer r.readers.Done()
		for {
			_, data, err := conn.Read(r.ioCtx)
			if err != nil {
				r.send(inspectorEvent{kind: "socket", err: err})
				return
			}
			r.send(inspectorEvent{kind: "message", data: data})
		}
	}()
	commands := []struct {
		method string
		params any
	}{
		{"Inspector.enable", nil}, {"Runtime.enable", nil}, {"Debugger.enable", nil},
		{"Debugger.setBreakpointsActive", map[string]bool{"active": true}},
		{"Debugger.addSymbolicBreakpoint", map[string]any{
			"symbol":        entrypointProbeSymbol(r.parser.ownerPrefix),
			"caseSensitive": true,
			"isRegex":       false,
			"options": map[string]any{
				"autoContinue": true,
				"actions":      []map[string]any{{"type": "probe", "id": entrypointProbeID, "data": "message"}},
			},
		}},
		{"Debugger.setPauseOnDebuggerStatements", map[string]bool{"enabled": false}},
		{"Debugger.setPauseOnExceptions", map[string]string{"state": "none"}},
		{"LifecycleReporter.enable", nil}, {"TestReporter.enable", nil},
	}
	r.parser.flush = r.flush
	for _, c := range commands {
		if _, err := r.initializeRequest(ctx, c.method, c.params); err != nil {
			return err
		}
	}
	// Load and compile only the adapter's module before project preloads can
	// install file-loader transformations. Do not evaluate it here: native
	// preload evaluation must still follow every configured project preload.
	expression := fmt.Sprintf("Promise.resolve(Loader.loadModule(%q, undefined, undefined))", r.observerPath)
	promiseID, err := r.initializeRequest(ctx, "Runtime.evaluate", map[string]string{"expression": expression})
	if err != nil {
		return err
	}
	if promiseID == "" {
		return errors.New("compiling Bun entrypoint observer did not return a promise")
	}
	if _, err := r.initializeRequest(ctx, "Runtime.awaitPromise", map[string]any{"promiseObjectId": promiseID, "returnByValue": true}); err != nil {
		return err
	}
	_, err = r.initializeRequest(ctx, "Inspector.initialized", nil)
	return err
}

// Initialization and barrier acknowledgements share one monotonically increasing
// request sequence, including notifications received while awaiting a reply.
func (r *inspectorRun) initializeRequest(ctx context.Context, method string, params any) (string, error) {
	r.nextRequest++
	requestID := r.nextRequest
	if err := wsjson.Write(ctx, r.conn, inspectorRequest{requestID, method, params}); err != nil {
		return "", err
	}
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case e := <-r.events:
			if e.kind == "message" {
				var reply struct {
					ID     int             `json:"id"`
					Error  json.RawMessage `json:"error"`
					Result struct {
						WasThrown bool `json:"wasThrown"`
						Result    struct {
							ObjectID    string `json:"objectId"`
							Description string `json:"description"`
						} `json:"result"`
					} `json:"result"`
				}
				if err := json.Unmarshal(e.data, &reply); err != nil {
					return "", err
				}
				if len(reply.Error) > 0 && string(reply.Error) != "null" {
					return "", fmt.Errorf("%s: %s", method, reply.Error)
				}
				if reply.ID == requestID {
					if reply.Result.WasThrown {
						return "", fmt.Errorf("%s: %s", method, reply.Result.Result.Description)
					}
					return reply.Result.Result.ObjectID, nil
				}
			}
			if err := r.consume(e); err != nil {
				return "", err
			}
			if r.waitSeen && method != "Inspector.initialized" {
				return "", fmt.Errorf("bun exited during inspector initialization: %v", r.waitErr)
			}
		}
	}
}

// A native hook remains pending until every preceding declaration/result has
// crossed the inspector socket. Release it only from the serialized coordinator.
func (r *inspectorRun) flush(id int) error {
	r.nextRequest++
	params := struct {
		Expression string `json:"expression"`
	}{fmt.Sprintf("this[%q](%d)", r.parser.ownerPrefix, id)}
	return wsjson.Write(r.ioCtx, r.conn, inspectorRequest{r.nextRequest, "Runtime.evaluate", params})
}

func (r *inspectorRun) run(ctx context.Context) error {
	var deadline <-chan time.Time
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	var transportErr error
	drainSocketClosed := false
	for {
		if r.waitSeen && r.socketClosed && r.outputOpen == 0 {
			// Bun normally exits without a close frame and can drop a partial
			// final frame. XML can repair those shutdown losses, not protocol
			// failures or messages rejected by our read limit.
			if transportErr != nil && !errors.Is(transportErr, io.EOF) && !errors.Is(transportErr, io.ErrUnexpectedEOF) {
				return fmt.Errorf("bun inspector connection lost: %w%s", transportErr, r.stderrDetail())
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			if !r.waitSeen {
				r.cancel()
				if transportErr == nil {
					transportErr = errors.New("inspector closed while Bun was still running")
				}
				return fmt.Errorf("bun inspector connection lost: %w%s", transportErr, r.stderrDetail())
			}
			// The native process has exited. Bound only its remaining output
			// and inspector drain; inherited writers are not a process failure.
			r.closeOutput()
			if r.conn != nil && !r.socketClosed {
				drainSocketClosed = true
				_ = r.conn.CloseNow()
			}
			deadline = nil
		case e := <-r.events:
			err := r.consume(e)
			if err != nil && e.kind != "socket" {
				return fmt.Errorf("bun inspector: %w", err)
			}
			// Retain reader failures in either Wait/socket order. Only normal
			// closure or EOF paired with process exit is expected shutdown.
			if e.kind == "socket" {
				transportErr = err
				if websocket.CloseStatus(err) == websocket.StatusNormalClosure || (drainSocketClosed && errors.Is(err, net.ErrClosed)) {
					transportErr = nil
				}
			}
			if (r.waitSeen || r.socketClosed) && timer == nil {
				timer = time.NewTimer(time.Second)
				deadline = timer.C
			}
		}
	}
}

func (r *inspectorRun) closeOutput() {
	for _, pipe := range r.outputPipes {
		if pipe != nil {
			_ = pipe.Close()
		}
	}
}

func (r *inspectorRun) close() {
	r.cancel()
	if r.conn != nil {
		_ = r.conn.CloseNow()
	}
	r.closeOutput()
	// One Wait owns the native process. The separately owned output readers
	// can now finish even when descendants still hold their inherited writers.
	// Consume every queued write before joining the readers.
	for !r.waitSeen || r.outputOpen > 0 {
		e := <-r.events
		if e.kind == "output" || e.kind == "output-closed" || e.kind == "wait" {
			_ = r.consume(e)
		}
	}
	r.stopIO()
	r.readers.Wait()
}

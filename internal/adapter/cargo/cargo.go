// Package cargo adapts stable Cargo and Rust's built-in libtest runner.
package cargo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

const runtimeID = "cargo:runtime"

// Adapter discovers and runs native Rust tests.
type Adapter struct {
	mu   sync.Mutex
	locs map[string]event.Location
}

func New() *Adapter { return &Adapter{locs: make(map[string]event.Location)} }

func (a *Adapter) Name() string { return "cargo" }

func (a *Adapter) Detect(dir string) (adapter.Detection, bool) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return adapter.Detection{}, false
	}
	for d := abs; ; d = filepath.Dir(d) {
		if info, err := os.Stat(filepath.Join(d, "Cargo.toml")); err == nil && info.Mode().IsRegular() {
			return adapter.Detection{RootDir: d}, true
		}
		if filepath.Dir(d) == d {
			return adapter.Detection{}, false
		}
	}
}

func (a *Adapter) Locate(id string) (event.Location, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	loc, ok := a.locs[id]
	return loc, ok
}

func (a *Adapter) remember(id string, loc event.Location) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if loc.File == "" {
		delete(a.locs, id)
	} else {
		a.locs[id] = loc
	}
}

func cargoCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "cargo", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CARGO_TERM_COLOR=never")
	cmd.WaitDelay = 2 * time.Second
	configureCancellation(cmd)
	return cmd
}

type listedTarget struct {
	target
	tests map[string]event.Location
}

func listTargets(ctx context.Context, dir string) ([]listedTarget, error) {
	targets, err := discoverTargets(ctx, dir)
	if err != nil {
		return nil, err
	}
	var listed []listedTarget
	for _, t := range targets {
		tests, err := listTarget(ctx, dir, t, nil)
		if err != nil {
			return nil, err
		}
		listed = append(listed, listedTarget{target: t, tests: tests})
	}
	return listed, nil
}

func listTarget(ctx context.Context, dir string, t target, filters []string) (map[string]event.Location, error) {
	cmd, err := targetCommand(ctx, dir, t, append([]string{"--list"}, filters...)...)
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("list Cargo tests for %s/%s: %w\n%s", t.packageName, t.displayName(), err, strings.TrimSpace(stderr.String()))
	}
	tests, err := listedTests(t, string(output))
	if err != nil {
		return nil, fmt.Errorf("list Cargo tests for %s/%s: %w", t.packageName, t.displayName(), err)
	}
	return tests, nil
}

func (a *Adapter) publish(t listedTarget, name string, emit adapter.Emit) {
	if len(t.tests) == 0 {
		return
	}
	packageID := t.packageNodeID()
	manifest := event.Location{File: filepath.Join(t.packageDir, "Cargo.toml")}
	a.remember(packageID, manifest)
	emit(event.NodeDiscovered(packageID, "", t.packageName, event.KindFile, &manifest))
	source := event.Location{File: t.source}
	a.remember(t.id(), source)
	emit(event.NodeDiscovered(t.id(), packageID, t.displayName(), event.KindSuite, &source))
	names := []string{name}
	if name == "" {
		names = sortedNames(t.tests)
	}
	for _, name := range names {
		loc := t.tests[name]
		id := testID(t.target, name)
		a.remember(id, loc)
		emit(event.NodeDiscovered(id, t.id(), name, event.KindTest, &loc))
	}
}

func sortedNames(tests map[string]event.Location) []string {
	names := make([]string, 0, len(tests))
	for name := range tests {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (a *Adapter) Discover(ctx context.Context, dir string, emit adapter.Emit) error {
	targets, err := listTargets(ctx, dir)
	if err != nil {
		return err
	}
	for _, t := range targets {
		a.publish(t, "", emit)
	}
	return nil
}

type invocation struct {
	listedTarget
	// An empty name runs the entire target, otherwise use libtest's exact filter.
	name string
}

func planRuns(targets []listedTarget, sel adapter.Selection) ([]invocation, error) {
	wanted := make(map[string]bool, len(sel.NodeIDs))
	for _, id := range sel.NodeIDs {
		wanted[id] = true
	}
	all := len(wanted) == 0 || wanted[runtimeID]
	delete(wanted, runtimeID)
	var runs []invocation
	for _, t := range targets {
		whole := all || wanted[t.packageNodeID()] || wanted[t.id()]
		delete(wanted, t.id())
		var selected []string
		for _, name := range sortedNames(t.tests) {
			id := testID(t.target, name)
			if wanted[id] {
				selected = append(selected, name)
			}
			delete(wanted, id)
		}
		// The engine expands selected containers into leaf IDs. A complete
		// set of leaves is equivalent to selecting the target itself.
		if len(t.tests) > 0 && (whole || len(selected) == len(t.tests)) {
			runs = append(runs, invocation{listedTarget: t})
		} else {
			for _, name := range selected {
				runs = append(runs, invocation{listedTarget: t, name: name})
			}
		}
	}
	for _, t := range targets {
		delete(wanted, t.packageNodeID())
	}
	if len(wanted) != 0 && !all {
		return nil, fmt.Errorf("cargo selection contains %d unknown or removed test nodes", len(wanted))
	}
	return runs, nil
}

func (a *Adapter) Run(ctx context.Context, dir string, sel adapter.Selection, emit adapter.Emit) error {
	emit(event.NodeFinished(runtimeID, event.StatusSkip, 0, nil))
	targets, err := listTargets(ctx, dir)
	if err != nil {
		return reportRuntime(ctx, emit, err)
	}
	runs, err := planRuns(targets, sel)
	if err != nil {
		return reportRuntime(ctx, emit, err)
	}
	var runErr error
	for _, run := range runs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		a.publish(run.listedTarget, run.name, emit)
		runErr = errors.Join(runErr, a.runTarget(ctx, dir, run, emit))
	}
	return reportRuntime(ctx, emit, runErr)
}

func reportRuntime(ctx context.Context, emit adapter.Emit, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		emit(event.NodeDiscovered(runtimeID, "", "Cargo runtime", event.KindTest, nil))
		emit(event.NodeFinished(runtimeID, event.StatusError, 0, &event.Failure{Message: err.Error()}))
	}
	return err
}

func (a *Adapter) runTarget(ctx context.Context, dir string, run invocation, emit adapter.Emit) error {
	args := []string{"--format", "pretty", "--test-threads=1"}
	known := run.tests
	if run.name != "" {
		if run.kind == "doc" {
			filters, err := docFilters(ctx, dir, run)
			if err != nil {
				return err
			}
			args = append(args, filters...)
		} else {
			args = append(args, "--exact", "--", run.name)
		}
		known = map[string]event.Location{run.name: run.tests[run.name]}
	}
	p := newRunParser(run.target, emit, a.remember, known)
	p.strictNames = run.name != ""
	stdout := &lineOutput{line: p.line, partial: p.partial}
	var stderr bytes.Buffer
	cmd, err := targetCommand(ctx, dir, run.target, args...)
	if err != nil {
		return err
	}
	cmd.Stdout = stdout
	cmd.Stderr = &stderr
	waitErr := cmd.Run()
	stdout.flush()
	failed, parseErr := p.finish()
	if stderr.Len() > 0 {
		emit(event.Output(run.id(), event.StreamStderr, stderr.String()))
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if parseErr != nil || (waitErr != nil && !failed) {
		return fmt.Errorf("run Cargo tests for %s/%s: %w\n%s", run.packageName, run.displayName(), errors.Join(waitErr, parseErr), strings.TrimSpace(stderr.String()))
	}
	return nil
}

// lineOutput retains incomplete native output across writes; libtest may emit
// the test prefix before the result. exec owns the output goroutine and waits
// for it before Run returns, so parsing and event delivery are serialized.
type lineOutput struct {
	pending []byte
	line    func(string)
	partial func(string)
}

func (w *lineOutput) Write(data []byte) (int, error) {
	n := len(data)
	for len(data) > 0 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			w.pending = append(w.pending, data...)
			if bytes.HasSuffix(w.pending, []byte(" ... ")) {
				w.partial(string(w.pending))
			}
			break
		}
		w.pending = append(w.pending, data[:i]...)
		w.line(strings.TrimSuffix(string(w.pending), "\r"))
		w.pending = w.pending[:0]
		data = data[i+1:]
	}
	return n, nil
}

func (w *lineOutput) flush() {
	if len(w.pending) > 0 {
		w.line(strings.TrimSuffix(string(w.pending), "\r"))
		w.pending = nil
	}
}

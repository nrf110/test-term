// Package playwright integrates Playwright Test through its native reporter API.
package playwright

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

//go:embed reporter.cjs
var reporterFS embed.FS

const prefix = "\x1eTEST_TERM_PLAYWRIGHT\t"
const runtimeID = "playwright:runtime"

type Adapter struct {
	mu    sync.Mutex
	nodes map[string]node
}

type node struct {
	parent   string
	location event.Location
	path     []string
}

type selectionPlan struct {
	lines []string
	ids   map[string]string
	paths map[string]bool
}

func New() *Adapter             { return &Adapter{nodes: make(map[string]node)} }
func (a *Adapter) Name() string { return "playwright" }

func (a *Adapter) Detect(dir string) (adapter.Detection, bool) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return adapter.Detection{}, false
	}
	for d := abs; ; d = filepath.Dir(d) {
		for _, ext := range []string{"ts", "js", "mts", "mjs", "cts", "cjs"} {
			if info, err := os.Stat(filepath.Join(d, "playwright.config."+ext)); err == nil && !info.IsDir() {
				return adapter.Detection{RootDir: d}, true
			}
		}
		var pkg struct{ Dependencies, DevDependencies map[string]json.RawMessage }
		if data, err := os.ReadFile(filepath.Join(d, "package.json")); err == nil && json.Unmarshal(data, &pkg) == nil {
			if pkg.Dependencies["@playwright/test"] != nil || pkg.DevDependencies["@playwright/test"] != nil {
				return adapter.Detection{RootDir: d}, true
			}
		}
		if filepath.Dir(d) == d {
			return adapter.Detection{}, false
		}
	}
}

func (a *Adapter) Locate(id string) (event.Location, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	n, ok := a.nodes[id]
	return n.location, ok && n.location.File != ""
}

func (a *Adapter) Discover(ctx context.Context, dir string, emit adapter.Emit) error {
	return a.execute(ctx, dir, nil, true, emit)
}

func (a *Adapter) Run(ctx context.Context, dir string, sel adapter.Selection, emit adapter.Emit) error {
	plan, err := a.selection(sel)
	if err == nil && plan != nil {
		// The native test list matches title prefixes. Check the actual collected
		// tests without dependencies before running them.
		err = a.execute(ctx, dir, plan, true, func(event.Event) {})
	}
	if err == nil {
		err = a.execute(ctx, dir, plan, false, emit)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		emit(event.NodeDiscovered(runtimeID, "", "Playwright (run error)", event.KindTest, nil))
		emit(event.NodeFinished(runtimeID, event.StatusError, 0, &event.Failure{Message: err.Error()}))
		a.mu.Lock()
		a.nodes[runtimeID] = node{}
		a.mu.Unlock()
	} else {
		a.mu.Lock()
		_, hadError := a.nodes[runtimeID]
		a.mu.Unlock()
		if hadError {
			emit(event.NodeFinished(runtimeID, event.StatusPass, 0, nil))
		}
	}
	return err
}

func (a *Adapter) selection(sel adapter.Selection) (*selectionPlan, error) {
	if len(sel.NodeIDs) == 0 {
		return nil, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	selected := make(map[string]bool, len(sel.NodeIDs))
	for _, id := range sel.NodeIDs {
		if id == runtimeID {
			return nil, nil
		}
		if _, ok := a.nodes[id]; !ok {
			return nil, fmt.Errorf("unknown Playwright node %q", id)
		}
		selected[id] = true
	}
	plan := &selectionPlan{ids: make(map[string]string), paths: make(map[string]bool)}
	for id, n := range a.nodes {
		if len(n.path) == 0 {
			continue
		}
		for ancestor := id; ancestor != ""; ancestor = a.nodes[ancestor].parent {
			if !selected[ancestor] {
				continue
			}
			line, err := testListLine(n.path)
			if err != nil {
				return nil, err
			}
			path := containerID(n.path)
			if !plan.paths[path] {
				plan.lines = append(plan.lines, line)
				plan.paths[path] = true
			}
			plan.ids[id] = line
			break
		}
	}
	if len(plan.lines) == 0 {
		return nil, errors.New("no Playwright tests selected")
	}
	sort.Strings(plan.lines)
	return plan, nil
}

func testListLine(path []string) (string, error) {
	for _, part := range path {
		if strings.ContainsAny(part, "\r\n›>") || strings.TrimSpace(part) != part {
			return "", fmt.Errorf("test list cannot represent Playwright title %q", part)
		}
	}
	if strings.ContainsAny(path[0], "[]") {
		return "", fmt.Errorf("test list cannot represent Playwright project %q", path[0])
	}
	parts := append([]string{"[" + path[0] + "]"}, path[1:]...)
	return strings.Join(parts, " › "), nil
}

func command(ctx context.Context, dir string, args []string) *exec.Cmd {
	for d := dir; ; d = filepath.Dir(d) {
		local := filepath.Join(d, "node_modules", ".bin", "playwright")
		if info, err := os.Stat(local); err == nil && !info.IsDir() {
			return exec.CommandContext(ctx, local, args...)
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	return exec.CommandContext(ctx, "npx", append([]string{"--no-install", "playwright"}, args...)...)
}

func (a *Adapter) execute(ctx context.Context, dir string, plan *selectionPlan, discover bool, emit adapter.Emit) error {
	tmp, err := os.MkdirTemp("", "tt-playwright-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	reporter := filepath.Join(tmp, "reporter.cjs")
	source, err := reporterFS.ReadFile("reporter.cjs")
	if err != nil {
		return err
	}
	if err := os.WriteFile(reporter, source, 0600); err != nil {
		return err
	}
	args := []string{"test", "--reporter=" + reporter}
	if discover {
		args = append(args, "--list")
	}
	if plan != nil {
		if discover {
			args = append(args, "--no-deps")
		}
		list := filepath.Join(tmp, "tests.txt")
		if err := os.WriteFile(list, []byte(strings.Join(plan.lines, "\n")+"\n"), 0600); err != nil {
			return err
		}
		args = append(args, "--test-list="+list)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	cmd := command(ctx, abs, args)
	cmd.Dir = abs
	stopCancellation := configureCancellation(cmd)
	p := parser{adapter: a, emit: emit, discover: discover, seen: make(map[string]bool), active: make(map[string]bool), selection: plan}
	if plan != nil {
		p.matched = make(map[string]bool, len(plan.ids))
	}
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &p, &stderr
	waitErr := cmd.Run()
	stopCancellation()
	if len(p.pending) > 0 {
		p.line(string(p.pending))
	}
	if stderr.Len() > 0 {
		emit(event.Output("", event.StreamStderr, stderr.String()))
	}
	for id := range p.active {
		emit(event.NodeFinished(id, event.StatusSkip, 0, nil))
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if p.err != nil {
		return p.err
	}
	if !p.began || !p.ended || p.status != "passed" && (discover || len(p.failed) == 0 || p.status != "failed") {
		return fmt.Errorf("incomplete Playwright run (status %q): %v\n%s\n%s", p.status, waitErr, stderr.String(), p.noise.String())
	}
	if waitErr != nil && (len(p.failed) == 0 || p.status != "failed") {
		return waitErr
	}
	return p.validateSelection()
}

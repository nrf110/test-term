package bun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
	"github.com/nrf110/test-term/internal/runner"
)

func requireBun(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("real Bun integration disabled in short mode")
	}
	path, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("Bun not installed")
	}
	return path
}
func project(t *testing.T, name string) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("testdata", "projects", name))
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
func runContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}
func collectNodes(s *engine.Session) map[string]*engine.Node {
	nodes := map[string]*engine.Node{}
	var walk func(*engine.Node)
	walk = func(n *engine.Node) {
		nodes[n.ID] = n
		for _, c := range n.Children {
			walk(c)
		}
	}
	for _, n := range s.Snapshot() {
		walk(n)
	}
	return nodes
}
func named(t *testing.T, s *engine.Session, name string) *engine.Node {
	t.Helper()
	for _, n := range collectNodes(s) {
		if n.Name == name {
			return n
		}
	}
	t.Fatalf("missing node %q", name)
	return nil
}
func awaitEvent(t *testing.T, ch <-chan event.Event, predicate func(event.Event) bool) event.Event {
	t.Helper()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	for {
		select {
		case e := <-ch:
			if predicate(e) {
				return e
			}
		case <-timer.C:
			t.Fatal("timed out waiting for Bun event")
			return event.Event{}
		}
	}
}
func awaitRun(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("Bun Run did not stop")
		return nil
	}
}

func TestRealBunTreeAndStableRerun(t *testing.T) {
	requireBun(t)
	t.Setenv("TT_BUN_GATE", "")
	a := New()
	s := engine.New()
	dir := project(t, "sample")
	ctx := runContext(t)
	if err := a.Discover(ctx, dir, s.Apply); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(ctx, dir, adapter.Selection{}, s.Apply); err != nil {
		t.Fatal(err)
	}
	want := map[string]event.Status{"adds": event.StatusPass, "fails intentionally": event.StatusFail, "skipped": event.StatusSkip, "future": event.StatusSkip, "still adds": event.StatusPass, "waits for release": event.StatusPass}
	for name, status := range want {
		if n := named(t, s, name); n.Status != status {
			t.Errorf("%s=%s want %s", name, n.Status, status)
		}
	}
	failure := named(t, s, "fails intentionally")
	if failure.Failure == nil || !strings.Contains(failure.Failure.Message, "Expected: 3") {
		t.Fatalf("assertion detail: %+v", failure.Failure)
	}
	if loc, ok := a.Locate(failure.ID); !ok || loc.Line != 5 || filepath.Base(loc.File) != "math.test.ts" {
		t.Fatalf("source location: %+v %v", loc, ok)
	}
	suite := named(t, s, "arithmetic")
	nested := named(t, s, "nested")
	leaf := named(t, s, "still adds")
	if suite.Kind != event.KindSuite || nested.ParentID != suite.ID || leaf.ParentID != nested.ID {
		t.Fatalf("incorrect hierarchy: %+v %+v %+v", suite, nested, leaf)
	}
	duplicates := map[string]bool{}
	for id, n := range collectNodes(s) {
		if n.Name == "same label" {
			duplicates[id] = true
			want := event.StatusPass
			if strings.HasSuffix(id, "#2") {
				want = event.StatusFail
			}
			if n.Status != want {
				t.Errorf("duplicate case %s=%s want %s", id, n.Status, want)
			}
		}
	}
	if len(duplicates) != 2 {
		t.Fatalf("test.each leaves=%v", duplicates)
	}
	if s.Get(runtimeID) != nil {
		t.Fatalf("ordinary assertion failure created runtime diagnostic: %+v", s.Get(runtimeID))
	}
	before := collectNodes(s)
	if err := a.Run(ctx, dir, adapter.Selection{}, s.Apply); err != nil {
		t.Fatal(err)
	}
	after := collectNodes(s)
	if len(before) != len(after) {
		t.Fatalf("rerun changed tree nodes: %d -> %d", len(before), len(after))
	}
	for id := range before {
		if after[id] == nil {
			t.Errorf("rerun lost stable ID %q", id)
		}
	}
}

func TestRealBunLiveAndCancellation(t *testing.T) {
	requireBun(t)
	for _, cancelRun := range []bool{false, true} {
		t.Run(map[bool]string{false: "release", true: "cancel"}[cancelRun], func(t *testing.T) {
			gate := filepath.Join(t.TempDir(), "release")
			t.Setenv("TT_BUN_GATE", gate)
			a := New()
			s := engine.New()
			sub := s.Subscribe(1024)
			defer sub.Close()
			ctx, cancel := context.WithCancel(runContext(t))
			defer cancel()
			dir := project(t, "sample")
			if err := a.Discover(ctx, dir, s.Apply); err != nil {
				t.Fatal(err)
			}
			// Bun versions differ in directory traversal order. Exact file arguments
			// make the live-before-release condition independent of that order.
			selection := adapter.Selection{NodeIDs: []string{"bun:math.test.ts", "bun:other_test.js"}}
			done := make(chan error, 1)
			go func() { done <- a.Run(ctx, dir, selection, s.Apply) }()
			fast, started := false, false
			awaitEvent(t, sub.C, func(e event.Event) bool {
				if e.Type == event.TypeNodeFinished && e.Status == event.StatusPass {
					fast = true
				}
				if e.Type == event.TypeNodeStarted {
					n := s.Get(e.NodeID)
					if n != nil && n.Name == "waits for release" {
						started = true
					}
				}
				return fast && started
			})
			select {
			case err := <-done:
				t.Fatalf("Run finished before external release: %v", err)
			default:
			}
			if cancelRun {
				cancel()
				if err := awaitRun(t, done); !errors.Is(err, context.Canceled) {
					t.Fatalf("cancel=%v", err)
				}
				if n := named(t, s, "waits for release"); n.Status != event.StatusSkip {
					t.Fatalf("cancelled gate=%s", n.Status)
				}
				if n := named(t, s, "adds"); n.Status != event.StatusPass {
					t.Fatalf("earlier pass changed=%s", n.Status)
				}
				for _, n := range collectNodes(s) {
					if n.Status == event.StatusRunning {
						t.Errorf("still running after cancellation: %s", n.ID)
					}
				}
				t.Setenv("TT_BUN_GATE", "")
				if err := a.Run(runContext(t), project(t, "sample"), adapter.Selection{}, s.Apply); err != nil {
					t.Fatalf("run after cancellation: %v", err)
				}
			} else {
				if err := os.WriteFile(gate, nil, 0600); err != nil {
					t.Fatal(err)
				}
				if err := awaitRun(t, done); err != nil {
					t.Fatal(err)
				}
				if n := named(t, s, "waits for release"); n.Status != event.StatusPass {
					t.Fatalf("released gate=%s", n.Status)
				}
			}
		})
	}
}

func TestRealBunSelectedAndFailedFiles(t *testing.T) {
	requireBun(t)
	t.Setenv("TT_BUN_GATE", "")
	a := New()
	s := engine.New()
	ctx := runContext(t)
	dir := project(t, "sample")
	r := runner.New(ctx, s, []adapter.Detected{{Adapter: a, Detection: adapter.Detection{RootDir: dir}}})
	if err := r.Discover(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(ctx, dir, adapter.Selection{}, s.Apply); err != nil {
		t.Fatal(err)
	}
	failing := named(t, s, "fails intentionally")
	sub := s.Subscribe(1024)
	defer sub.Close()
	r.Run(engine.Selection{Failed: true})
	started := map[string]bool{}
	awaitEvent(t, sub.C, func(e event.Event) bool {
		if e.Type == event.TypeNodeStarted {
			started[e.NodeID] = true
		}
		return e.Type == event.TypeRunFinished
	})
	if !started[failing.ID] {
		t.Fatal("failed rerun omitted failed test")
	}
	if !started[named(t, s, "adds").ID] {
		t.Fatal("failed rerun did not run containing file")
	}
	if started[named(t, s, "waits for release").ID] {
		t.Fatal("failed rerun ran unrelated file")
	}
	other := engine.New()
	if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: []string{failing.ID}}, other.Apply); err != nil {
		t.Fatal(err)
	}
	for _, n := range collectNodes(other) {
		if n.Name == "waits for release" {
			t.Fatal("selected leaf ran unrelated file")
		}
	}
	if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: []string{"bun:unknown"}}, other.Apply); err == nil {
		t.Fatal("unknown selection ran all")
	}
}

func TestRealBunRuntimeErrorsAndRecovery(t *testing.T) {
	bunPath := requireBun(t)
	t.Setenv("TT_BUN_GATE", "")
	a := New()
	s := engine.New()
	ctx := runContext(t)
	if err := a.Run(ctx, project(t, "load-error"), adapter.Selection{}, s.Apply); err == nil {
		t.Fatal("load error was not returned")
	}
	n := s.Get(runtimeID)
	if n == nil || n.Status != event.StatusError || n.Failure == nil || !strings.Contains(n.Failure.Message, "Bun fixture failed while loading") {
		t.Fatalf("load diagnostic: %+v", n)
	}
	if err := a.Run(ctx, project(t, "syntax-error"), adapter.Selection{}, s.Apply); err == nil {
		t.Fatal("syntax error was not returned")
	}
	n = s.Get(runtimeID)
	if n == nil || n.Status != event.StatusError || n.Failure == nil || !strings.Contains(n.Failure.Message, filepath.Join(project(t, "syntax-error"), "broken.test.ts")) {
		t.Fatalf("syntax diagnostic lacks its source file: %+v", n)
	}
	t.Setenv("PATH", t.TempDir())
	if err := a.Run(ctx, project(t, "sample"), adapter.Selection{}, s.Apply); err == nil {
		t.Fatal("missing executable accepted")
	}
	n = s.Get(runtimeID)
	if n == nil || n.Failure == nil || !strings.Contains(n.Failure.Message, "Bun is not available on PATH") {
		t.Fatalf("missing runtime diagnostic: %+v", n)
	}
	t.Setenv("PATH", filepath.Dir(bunPath))
	if err := a.Run(ctx, project(t, "sample"), adapter.Selection{NodeIDs: []string{runtimeID}}, s.Apply); err != nil {
		t.Fatal(err)
	}
	if n = s.Get(runtimeID); n.Status != event.StatusSkip || n.Failure != nil {
		t.Fatalf("stale runtime error: %+v", n)
	}
}

func TestRealBunLargeFailureAndExactPath(t *testing.T) {
	requireBun(t)
	dir := t.TempDir()
	filename := "file with spaces.test.ts"
	id := "bun:file with spaces.test.ts"
	if runtime.GOOS != "windows" {
		filename = "file with :: spaces.test.ts"
		id = "bun:file with %3A%3A spaces.test.ts"
	}
	source := "import {test,expect} from 'bun:test';\ntest('large :: failure',()=>expect(false, 'EXPECTED-'+ 'x'.repeat(70000)).toBe(true));\n"
	if err := os.WriteFile(filepath.Join(dir, filename), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	a := New()
	s := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, dir, s.Apply); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: []string{id}}, s.Apply); err != nil {
		t.Fatal(err)
	}
	n := named(t, s, "large :: failure")
	if n.Status != event.StatusFail || n.Failure == nil || len(n.Failure.Message) < 70000 || !strings.Contains(n.Failure.Message, "EXPECTED-") {
		t.Fatalf("large failure truncated: status=%s failure=%v", n.Status, n.Failure != nil)
	}
	if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: []string{n.ID}}, s.Apply); err != nil {
		t.Fatal(err)
	}
	if s.Get(runtimeID) != nil {
		t.Fatalf("transport failure: %+v", s.Get(runtimeID))
	}
}

func TestRealBunCancellationWithInheritedOutput(t *testing.T) {
	requireBun(t)
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pipe-holder.pid")
	// A long-lived Bun descendant retains the inherited descriptors until this
	// test cleans it up, without depending on a POSIX shell or sleep duration.
	source := fmt.Sprintf(`import {test,expect} from "bun:test";
import {writeFileSync} from "node:fs";
test("spawns pipe holder", () => {
  const child = Bun.spawn([process.execPath, "-e", "setInterval(() => {}, 1000)"], {stdout:"inherit", stderr:"inherit"});
  writeFileSync(%q, String(child.pid));
  child.unref();
  expect(child.pid).toBeGreaterThan(0);
});
test("waits for cancellation", () => Promise.withResolvers().promise, 30000);
`, pidFile)
	if err := os.WriteFile(filepath.Join(dir, "inherited.test.ts"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(runContext(t))
	session := engine.New()
	sub := session.Subscribe(1024)
	defer sub.Close()
	done := make(chan error, 1)
	returned := false
	t.Cleanup(func() {
		cancel()
		if data, err := os.ReadFile(pidFile); err == nil {
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				t.Errorf("pipe holder PID: %v", err)
			} else if process, err := os.FindProcess(pid); err == nil {
				_ = process.Kill()
			}
		}
		if !returned {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("Bun Run did not join after descendant cleanup")
			}
		}
	})
	go func() { done <- New().Run(ctx, dir, adapter.Selection{}, session.Apply) }()
	passed, waiting := false, false
	awaitEvent(t, sub.C, func(e event.Event) bool {
		if e.Type == event.TypeNodeFinished && e.Status == event.StatusPass {
			passed = true
		}
		if e.Type == event.TypeNodeStarted {
			if node := session.Get(e.NodeID); node != nil && node.Name == "waits for cancellation" {
				waiting = true
			}
		}
		return passed && waiting
	})
	cancel()
	err := awaitRun(t, done)
	returned = true
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation with inherited output: %v", err)
	}
	if node := named(t, session, "spawns pipe holder"); node.Status != event.StatusPass {
		t.Fatalf("completed test changed after cancellation: %+v", node)
	}
	if node := named(t, session, "waits for cancellation"); node.Status != event.StatusSkip {
		t.Fatalf("cancelled test still in flight: %+v", node)
	}
	if node := session.Get(runtimeID); node != nil {
		t.Fatalf("cancellation manufactured a runtime error: %+v", node)
	}
}

func TestRealBunOrdinaryStderrEndpoints(t *testing.T) {
	requireBun(t)
	dir := t.TempDir()
	source := `import {test,expect} from "bun:test";
test("logs websocket URLs", () => {
  console.error("ws://example.com/socket");
  console.error("ws://127.0.0.1:1/not-the-inspector");
  console.error("ws:not-an-endpoint");
  expect(1).toBe(1);
});
test("continues after logging", () => expect(2).toBe(2));
`
	if err := os.WriteFile(filepath.Join(dir, "output.test.ts"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	session := engine.New()
	var stderr strings.Builder
	err := New().Run(runContext(t), dir, adapter.Selection{}, func(e event.Event) {
		session.Apply(e)
		if e.Type == event.TypeOutput && e.Stream == event.StreamStderr {
			stderr.WriteString(e.Text)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"logs websocket URLs", "continues after logging"} {
		if node := named(t, session, name); node.Status != event.StatusPass {
			t.Fatalf("ordinary output interrupted execution: %+v", node)
		}
	}
	for _, text := range []string{"ws://example.com/socket", "ws://127.0.0.1:1/not-the-inspector", "ws:not-an-endpoint"} {
		if !strings.Contains(stderr.String(), text) {
			t.Errorf("ordinary stderr was not emitted: %q", text)
		}
	}
	if node := session.Get(runtimeID); node != nil {
		t.Fatalf("ordinary output created a runtime error: %+v", node)
	}
}

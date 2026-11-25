package bun

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
)

func TestInspectorExitAndSocketOrdering(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		benign bool
	}{
		{"message limit", fmt.Errorf("reading message: %w", websocket.ErrMessageTooBig), false},
		{"protocol failure", websocket.CloseError{Code: websocket.StatusProtocolError, Reason: "invalid frame"}, false},
		{"normal close", websocket.CloseError{Code: websocket.StatusNormalClosure}, true},
		{"EOF", fmt.Errorf("reading frame header: %w", io.EOF), true},
		{"partial final frame", fmt.Errorf("reading frame payload: %w", io.ErrUnexpectedEOF), true},
	} {
		for _, waitFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/wait-first=%v", tc.name, waitFirst), func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				r := inspectorRun{events: make(chan inspectorEvent, 2)}
				socket := inspectorEvent{kind: "socket", err: tc.err}
				wait := inspectorEvent{kind: "wait"}
				if waitFirst {
					r.events <- wait
					r.events <- socket
				} else {
					r.events <- socket
					r.events <- wait
				}
				err := r.run(ctx)
				if tc.benign {
					if err != nil {
						t.Fatalf("ordinary shutdown became a transport failure: %v", err)
					}
				} else if !errors.Is(err, tc.err) {
					t.Fatalf("process exit hid inspector failure %v: %v", tc.err, err)
				}
			})
		}
	}
}

func TestRealBunOversizedInspectorErrorAndRecovery(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	writeBunFiles(t, dir, map[string]string{
		"large.test.ts": "import {test,expect} from 'bun:test';\ntest('completed',()=>expect(1).toBe(1));\ntest('oversized',()=>{throw new Error('x'.repeat(17*1024*1024))});\n",
	})
	a := New()
	s := engine.New()
	ctx := runContext(t)
	err := a.Run(ctx, dir, adapter.Selection{}, s.Apply)
	if !errors.Is(err, websocket.ErrMessageTooBig) {
		t.Fatalf("oversized inspector failure was hidden: %v", err)
	}
	diagnostic := s.Get(runtimeID)
	if diagnostic == nil || diagnostic.Status != event.StatusError || diagnostic.Failure == nil || !strings.Contains(diagnostic.Failure.Message, websocket.ErrMessageTooBig.Error()) {
		t.Fatalf("message limit is not visible as an infrastructure error: %+v", diagnostic)
	}
	if completed := named(t, s, "completed"); completed.Status != event.StatusPass {
		t.Fatalf("transport failure changed completed result: %+v", completed)
	}
	if oversized := named(t, s, "oversized"); oversized.Status != event.StatusError {
		t.Fatalf("transport failure left an unfinished or fabricated assertion result: %+v", oversized)
	}
	writeBunFiles(t, dir, map[string]string{
		"large.test.ts": "import {test,expect} from 'bun:test';\ntest('completed',()=>expect(1).toBe(1));\ntest('oversized',()=>expect(2).toBe(2));\n",
	})
	if err := a.Run(ctx, dir, adapter.Selection{}, s.Apply); err != nil {
		t.Fatal(err)
	}
	if sum := s.Summary(); sum.Passed != 2 || sum.Errored != 0 || sum.Failed != 0 {
		t.Fatalf("runtime did not recover from inspector limit failure: %+v", sum)
	}
	if diagnostic := s.Get(runtimeID); diagnostic.Status != event.StatusSkip || diagnostic.Failure != nil {
		t.Fatalf("recovered run retained inspector failure: %+v", diagnostic)
	}
}

func TestRealBunSuccessfulExitWithInheritedOutput(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	pidFile := filepath.Join(dir, "pipe-holder.pid")
	releaseFile := filepath.Join(dir, "release")
	ackFile := filepath.Join(dir, "alive")
	childSource := fmt.Sprintf(`setInterval(async () => {
  if (await Bun.file(%q).exists()) await Bun.write(%q, "alive");
}, 10);`, releaseFile, ackFile)
	writeBunFiles(t, dir, map[string]string{
		"inherited.test.ts": fmt.Sprintf(`import {test,expect} from "bun:test";
import {writeFileSync} from "node:fs";
test("spawns pipe holder", () => {
  const child = Bun.spawn([process.execPath, "-e", %q], {stdout:"inherit", stderr:"inherit"});
  writeFileSync(%q, String(child.pid));
  child.unref();
  expect(child.pid).toBeGreaterThan(0);
});
`, childSource, pidFile),
	})
	ctx, cancel := context.WithCancel(runContext(t))
	session := engine.New()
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
	err := awaitRun(t, done)
	returned = true
	if err != nil {
		t.Fatalf("successful native exit with inherited output: %v", err)
	}
	if node := named(t, session, "spawns pipe holder"); node.Status != event.StatusPass {
		t.Fatalf("native exit changed completed test: %+v", node)
	}
	if node := session.Get(runtimeID); node != nil {
		t.Fatalf("inherited writers manufactured a runtime error: %+v", node)
	}
	// Prove the adapter did not achieve bounded shutdown by killing the child.
	if err := os.WriteFile(releaseFile, nil, 0600); err != nil {
		t.Fatal(err)
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if data, err := os.ReadFile(ackFile); err == nil && string(data) == "alive" {
			break
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal("unref child did not survive successful Bun shutdown")
		}
	}
}

func TestRealBunTransportLossWhileProcessRunning(t *testing.T) {
	bunPath := requireBun(t)
	dir := ownershipProject(t)
	writeBunFiles(t, dir, map[string]string{
		"transport.test.ts": `import {test,expect} from "bun:test";
test("already completed", () => expect(1).toBe(1));
test("waits for transport loss", () => Promise.withResolvers().promise, 30000);
`,
	})
	ctx := runContext(t)
	childCtx, cancel := context.WithCancel(ctx)
	ioCtx, stopIO := context.WithCancel(context.Background())
	session := engine.New()
	sub := session.Subscribe(1024)
	defer sub.Close()
	r := &inspectorRun{
		parser: newRunParser(dir, session.Apply), emit: session.Apply,
		events: make(chan inspectorEvent, 256), ioCtx: ioCtx, stopIO: stopIO, cancel: cancel,
	}
	r.parser.ownerPrefix = "__tt_test_transport_owner:"
	cmd := exec.CommandContext(childCtx, bunPath, "test", "--inspect-wait=127.0.0.1:0", "--preload="+ownershipObserver(t, r))
	cmd.Dir = dir
	if err := r.start(cmd); err != nil {
		cancel()
		stopIO()
		t.Fatal(err)
	}
	startup, stopStartup := context.WithTimeout(ctx, 10*time.Second)
	err := r.initialize(startup)
	stopStartup()
	if err != nil {
		r.close()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	returned := false
	t.Cleanup(func() {
		cancel()
		if !returned {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("Bun inspector did not join after cancellation")
			}
		}
	})
	go func() {
		err := r.run(ctx)
		r.close()
		done <- err
	}()
	awaitEvent(t, sub.C, func(e event.Event) bool {
		if e.Type != event.TypeNodeStarted {
			return false
		}
		node := session.Get(e.NodeID)
		return node != nil && node.Name == "waits for transport loss"
	})
	if err := r.conn.CloseNow(); err != nil {
		t.Fatal(err)
	}
	err = awaitRun(t, done)
	returned = true
	if err == nil || !strings.Contains(err.Error(), "Bun inspector connection lost") {
		t.Fatalf("live Bun socket loss was not reported: %v", err)
	}
	if !r.waitSeen || r.outputOpen != 0 || cmd.ProcessState == nil {
		t.Fatalf("Run returned without joining process and output: wait=%v output=%d state=%v", r.waitSeen, r.outputOpen, cmd.ProcessState)
	}
	if node := named(t, session, "already completed"); node.Status != event.StatusPass {
		t.Fatalf("socket loss changed completed test: %+v", node)
	}
}

func TestRealBunFastGeneratedSuiteStreamsWithoutFinalReport(t *testing.T) {
	bunPath := requireBun(t)
	for _, failure := range []bool{false, true} {
		t.Run(fmt.Sprintf("failure-%v", failure), func(t *testing.T) {
			dir := ownershipProject(t)
			writeBunFiles(t, dir, map[string]string{
				"helper.ts": "import {test} from 'bun:test';\n" +
					"export function define(fail=false){test('same',()=>{if(fail)throw new Error('burst assertion')});}\n",
				"dense.test.ts": fmt.Sprintf("import {describe} from 'bun:test';import {define} from './helper';\n"+
					"define();for(let i=0;i<200;i++){const callback=()=>define(%t&&i===199);if(i%%2){describe('(unnamed)',callback);}else{describe(callback);}}\n", failure),
			})
			ctx := runContext(t)
			childCtx, cancel := context.WithCancel(ctx)
			ioCtx, stopIO := context.WithCancel(context.Background())
			session := engine.New()
			r := &inspectorRun{
				parser: newRunParser(dir, session.Apply), emit: session.Apply,
				events: make(chan inspectorEvent, 256), ioCtx: ioCtx, stopIO: stopIO, cancel: cancel,
			}
			r.parser.ownerPrefix = "__tt_test_burst_owner:"
			// No JUnit reporter: every result and source below must come from
			// the live inspector, not successful end-of-run reconstruction.
			cmd := exec.CommandContext(childCtx, bunPath, "test", "--inspect-wait=127.0.0.1:0", "--preload="+ownershipObserver(t, r))
			cmd.Dir = dir
			if err := r.start(cmd); err != nil {
				cancel()
				stopIO()
				t.Fatal(err)
			}
			defer r.close()
			startup, stopStartup := context.WithTimeout(ctx, 10*time.Second)
			err := r.initialize(startup)
			stopStartup()
			if err == nil {
				err = r.run(ctx)
			}
			if err != nil {
				t.Fatalf("fast native run: %v%s", err, r.stderrDetail())
			}
			failed := 0
			if failure {
				failed = 1
			}
			if sum := session.Summary(); sum.Total != 201 || sum.Passed != 201-failed || sum.Failed != failed || sum.Errored != 0 {
				t.Fatalf("fast native outcomes were lost: %+v%s", sum, r.stderrDetail())
			}
			if suites := ownershipNodesOfKind(session, event.KindSuite); len(suites) != 200 {
				t.Fatalf("lost generated suite hierarchy: got %d suites", len(suites))
			}
			for _, node := range ownershipNodesOfKind(session, event.KindTest) {
				if node.Location == nil || node.Location.File != filepath.Join(dir, "helper.ts") || node.Location.Line != 2 {
					t.Fatalf("lost generated declaration source: %+v", node)
				}
				if node.Status == event.StatusFail && (node.Failure == nil || !strings.Contains(node.Failure.Message, "burst assertion")) {
					t.Fatalf("lost final assertion detail: %+v", node)
				}
			}
		})
	}
}

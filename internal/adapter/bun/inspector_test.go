package bun

import (
	"context"
	"errors"
	"fmt"
	"io"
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

package bun

import (
	"path/filepath"
	"testing"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
)

func TestRealBunEmptyExceptionsRemainTestResults(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	writeBunFiles(t, dir, map[string]string{
		"empty.test.ts": `import {test,expect} from 'bun:test';
test('empty string',()=>{throw ''});
test('empty Error',()=>{const error=new Error('');error.name='';throw error});
test.failing('expected empty exception',()=>{throw ''});
test('later pass',()=>expect(1).toBe(1));
`,
	})
	a := New()
	s := engine.New()
	if err := a.Run(runContext(t), dir, adapter.Selection{}, s.Apply); err != nil {
		t.Fatal(err)
	}
	if diagnostic := s.Get(runtimeID); diagnostic != nil {
		t.Fatalf("valid empty exception became an infrastructure failure: %+v", diagnostic)
	}
	if sum := s.Summary(); sum.Total != 4 || sum.Failed != 2 || sum.Passed != 2 || sum.Errored != 0 {
		t.Fatalf("empty exceptions changed native outcomes: %+v", sum)
	}
	for _, name := range []string{"empty string", "empty Error"} {
		n := named(t, s, name)
		if n.Status != event.StatusFail || n.Failure == nil || len(n.Failure.Frames) == 0 {
			t.Fatalf("empty exception lost failure/source context: %+v", n)
		}
		frame := n.Failure.Frames[0]
		loc, ok := a.Locate(n.ID)
		if frame.File != filepath.Join(dir, "empty.test.ts") || frame.Line <= 0 || !ok || loc.File != frame.File || loc.Line != frame.Line {
			t.Fatalf("empty exception lost its jump target: frame=%+v location=%+v", frame, loc)
		}
	}
	if n := named(t, s, "expected empty exception"); n.Status != event.StatusPass || n.Failure != nil {
		t.Fatalf("expected empty exception leaked failure detail: %+v", n)
	}
	if n := named(t, s, "later pass"); n.Status != event.StatusPass {
		t.Fatalf("empty exception stopped subsequent native execution: %+v", n)
	}
}

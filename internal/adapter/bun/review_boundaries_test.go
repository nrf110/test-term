package bun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
)

func TestDiscoverBunConfiguredFileRoot(t *testing.T) {
	for _, link := range []bool{false, true} {
		t.Run(fmt.Sprintf("symlink-%v", link), func(t *testing.T) {
			root := ownershipProject(t)
			target := "entry.test.ts"
			if link {
				target = "source"
			}
			writeBunFiles(t, root, map[string]string{
				"bunfig.toml":   "[test]\nroot = 'entry.test.ts'\n",
				target:          "import {test} from 'bun:test'; test('configured file',()=>{});",
				"other.test.ts": "throw new Error('discovery must not execute or scan siblings');",
			})
			if link {
				if err := os.Symlink(target, filepath.Join(root, "entry.test.ts")); err != nil {
					t.Fatal(err)
				}
			}
			a, s := New(), engine.New()
			if detection, ok := a.Detect(root); !ok || detection.RootDir != root {
				t.Fatalf("configured file not detected: %+v, %v", detection, ok)
			}
			if err := a.Discover(context.Background(), root, s.Apply); err != nil {
				t.Fatal(err)
			}
			id := "bun:" + target
			roots := s.Snapshot()
			if len(roots) != 1 || roots[0].ID != id || roots[0].Kind != event.KindFile || roots[0].Location == nil || roots[0].Location.File != filepath.Join(root, target) {
				t.Fatalf("configured root discovery = %+v", roots)
			}
			if loc, ok := a.Locate(id); !ok || loc.File != filepath.Join(root, target) {
				t.Fatalf("configured root location = %+v, %v", loc, ok)
			}
		})
	}
}

func TestRealBunConfiguredFileRoot(t *testing.T) {
	requireBun(t)
	root := ownershipProject(t)
	writeBunFiles(t, root, map[string]string{
		"bunfig.toml":   "[test]\nroot = 'entry.test.ts'\n",
		"entry.test.ts": "import {test} from 'bun:test'; test('configured file',()=>{});",
		"other.test.ts": "throw new Error('file-root run must not execute siblings');",
	})
	a, s := New(), engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, root, s.Apply); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(ctx, root, adapter.Selection{}, s.Apply); err != nil {
		t.Fatal(err)
	}
	if sum := s.Summary(); sum.Total != 1 || sum.Passed != 1 || sum.Errored != 0 {
		t.Fatalf("configured file run = %+v", sum)
	}
	if n := named(t, s, "configured file"); n.ParentID != "bun:entry.test.ts" || n.Status != event.StatusPass {
		t.Fatalf("configured file identity = %+v", n)
	}
}

func TestParserNonLocalFileSources(t *testing.T) {
	var rec parserRecorder
	p := newRunParser("/PROJECT", rec.emit)
	enterFile(t, p, "/PROJECT/entry.test.ts")
	now := time.Now()
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":1,"name":"remote declaration","url":"file://example.invalid/remote.ts","line":2}}`,
		`{"method":"TestReporter.start","params":{"id":1}}`,
		`{"method":"LifecycleReporter.error","params":{"name":"Error","message":"remote failure","urls":["file://example.invalid/remote.ts","/PROJECT/user.ts"],"lineColumns":[7,8,11,12]}}`,
		`{"method":"TestReporter.end","params":{"id":1,"status":"fail"}}`)
	id := "bun:entry.test.ts::test:remote+declaration@2#1"
	got := rec.last(t, event.TypeNodeFinished, id)
	if got.Status != event.StatusFail || got.Failure == nil || got.Failure.Message != "Error: remote failure" || len(got.Failure.Frames) != 1 || got.Failure.Frames[0] != (event.Frame{File: "/PROJECT/user.ts", Line: 11, Col: 12}) || p.hadDiagnostic {
		t.Fatalf("remote source changed ordinary failure: %+v", got)
	}
	if loc := p.locs[id]; loc != (event.Location{File: "/PROJECT/user.ts", Line: 11, Col: 12}) {
		t.Fatalf("remaining user frame not navigable: %+v", loc)
	}
	feed(t, p, now,
		`{"method":"TestReporter.found","params":{"id":2,"name":"known declaration","url":"/PROJECT/entry.test.ts","line":5}}`,
		`{"method":"TestReporter.start","params":{"id":2}}`,
		`{"method":"LifecycleReporter.error","params":{"message":"remote only","urls":["file://example.invalid/remote.ts"],"lineColumns":[7,8]}}`,
		`{"method":"TestReporter.end","params":{"id":2,"status":"fail"}}`)
	id = "bun:entry.test.ts::test:known+declaration@5#1"
	got = rec.last(t, event.TypeNodeFinished, id)
	if got.Status != event.StatusFail || got.Failure == nil || len(got.Failure.Frames) != 0 || p.locs[id] != (event.Location{File: "/PROJECT/entry.test.ts", Line: 5}) {
		t.Fatalf("remote frame replaced known declaration: %+v, %+v", got, p.locs[id])
	}
	// Invalid local URL metadata is still an inspector error, not silently dropped.
	if _, err := p.errorDetail([]byte(`{"message":"malformed","urls":["file:///PROJECT/bad%zz.ts"],"lineColumns":[1,1]}`)); err == nil {
		t.Fatal("malformed local metadata was ignored")
	}
}

func TestRealBunRemoteErrorFrameDoesNotAbortReporting(t *testing.T) {
	requireBun(t)
	root := ownershipProject(t)
	writeBunFiles(t, root, map[string]string{
		"package.json": bunScriptPackage(t, "bun test"),
		"entry.test.ts": `import {test} from 'bun:test';
test('remote error',new Function("throw new Error('REMOTE_PROBE');\n//# sourceURL=file://example.invalid/remote.ts"));
test('later',async()=>{await Bun.sleep(500)});
`,
	})
	a, s := New(), engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, root, s.Apply); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(ctx, root, adapter.Selection{}, s.Apply); err != nil {
		t.Fatal(err)
	}
	if sum := s.Summary(); sum.Total != 2 || sum.Passed != 1 || sum.Failed != 1 || sum.Errored != 0 {
		t.Fatalf("remote frame interrupted native outcomes: %+v", sum)
	}
	failed := named(t, s, "remote error")
	if failed.Status != event.StatusFail || failed.Failure == nil || !strings.Contains(failed.Failure.Message, "REMOTE_PROBE") {
		t.Fatalf("remote failure detail lost: %+v", failed)
	}
	if failed.Location != nil && failed.Location.File != filepath.Join(root, "entry.test.ts") {
		t.Fatalf("remote frame replaced declaration: %+v", failed.Location)
	}
	for _, frame := range failed.Failure.Frames {
		if strings.Contains(frame.File, "example.invalid") {
			t.Fatalf("remote frame is a local jump target: %+v", frame)
		}
	}
	if later := named(t, s, "later"); later.Status != event.StatusPass {
		t.Fatalf("later test did not complete: %+v", later)
	}
}

func TestDiscoverBunConfiguredFileRootCancellation(t *testing.T) {
	root := ownershipProject(t)
	writeBunFiles(t, root, map[string]string{
		"bunfig.toml":   "[test]\nroot='entry.test.ts'\n",
		"entry.test.ts": "import 'bun:test';",
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := New().Discover(ctx, root, func(event.Event) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("file-root discovery lost cancellation: %v", err)
	}
}

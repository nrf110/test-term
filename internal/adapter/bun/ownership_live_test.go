package bun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
)

func TestRealBunImportedHelperLiveAndCancellation(t *testing.T) {
	requireBun(t)
	for _, nested := range []bool{false, true} {
		t.Run(map[bool]string{false: "top-level", true: "helper-describe"}[nested], func(t *testing.T) {
			for _, cancelRun := range []bool{false, true} {
				t.Run(map[bool]string{false: "release", true: "cancel"}[cancelRun], func(t *testing.T) {
					dir := ownershipProject(t)
					release := filepath.Join(dir, "release")
					declarations := "test('helper fast pass', () => expect(1).toBe(1));\n" +
						"test('helper gated', async () => { await gate.promise; expect(2).toBe(2); }, 30000);\n"
					if nested {
						declarations = "describe('helper suite', () => {\n" + declarations + "});\n"
					}
					writeBunFiles(t, dir, map[string]string{
						"helper.ts": "import {test, describe, expect, afterAll} from 'bun:test';\n" +
							"import {watch, existsSync} from 'node:fs';\n" +
							fmt.Sprintf("const release = %q;\n", release) +
							"const gate = Promise.withResolvers<void>();\n" +
							"const watcher = watch(import.meta.dir, () => { if (existsSync(release)) { watcher.close(); gate.resolve(); } });\n" +
							"afterAll(() => watcher.close());\n" + declarations,
						"main.test.ts": "import './helper';\n",
					})
					a := New()
					s := engine.New()
					sub := s.Subscribe(1024)
					defer sub.Close()
					ctx, cancel := context.WithCancel(runContext(t))
					if err := a.Discover(ctx, dir, s.Apply); err != nil {
						cancel()
						t.Fatal(err)
					}
					done := make(chan error, 1)
					go func() { done <- a.Run(ctx, dir, adapter.Selection{}, s.Apply) }()
					returned := false
					defer func() {
						cancel()
						if !returned {
							select {
							case <-done:
							case <-time.After(5 * time.Second):
								t.Error("helper run did not stop after cleanup cancellation")
							}
						}
					}()
					fastFinished, gateStarted := false, false
					for !fastFinished || !gateStarted {
						select {
						case e := <-sub.C:
							node := s.Get(e.NodeID)
							if node == nil {
								continue
							}
							if e.Type == event.TypeNodeFinished && node.Name == "helper fast pass" && e.Status == event.StatusPass {
								fastFinished = true
							}
							if e.Type == event.TypeNodeStarted && node.Name == "helper gated" {
								gateStarted = true
							}
						case err := <-done:
							returned = true
							t.Fatalf("Run ended before live helper events and external release: %v", err)
						case <-ctx.Done():
							t.Fatalf("waiting for live helper fast finish and gated start: %v", ctx.Err())
						}
					}
					select {
					case err := <-done:
						returned = true
						t.Fatalf("Run ended before external release: %v", err)
					default:
					}
					fast, gated := named(t, s, "helper fast pass"), named(t, s, "helper gated")
					if fast.Status != event.StatusPass || gated.Status != event.StatusRunning {
						t.Fatalf("helper events were not applied live: fast=%+v gated=%+v", fast, gated)
					}
					files := ownershipNodesOfKind(s, event.KindFile)
					if len(files) != 1 || files[0].Location == nil || files[0].Location.File != filepath.Join(dir, "main.test.ts") {
						t.Fatalf("live helper created a phantom file root: %+v", files)
					}
					for _, node := range []*engine.Node{fast, gated} {
						if node.Location == nil || node.Location.File != filepath.Join(dir, "helper.ts") || node.Location.Line <= 0 {
							t.Fatalf("live helper lost declaration source: %+v", node)
						}
						parent := s.Get(node.ParentID)
						if nested {
							if parent == nil || parent.Kind != event.KindSuite || parent.Name != "helper suite" {
								t.Fatalf("live helper lost its declared suite: %+v", parent)
							}
							parent = s.Get(parent.ParentID)
						}
						if parent == nil || parent.ID != files[0].ID {
							t.Fatalf("live helper has wrong owning entrypoint: %+v", node)
						}
					}
					if cancelRun {
						cancel()
					} else if err := os.WriteFile(release, nil, 0600); err != nil {
						t.Fatal(err)
					}
					err := awaitRun(t, done)
					returned = true
					if cancelRun {
						if !errors.Is(err, context.Canceled) {
							t.Fatalf("cancelled helper run: %v", err)
						}
					} else if err != nil {
						t.Fatal(err)
					}
					wantGate := event.StatusPass
					if cancelRun {
						wantGate = event.StatusSkip
					}
					if got := s.Get(fast.ID); got == nil || got.Status != event.StatusPass {
						t.Fatalf("completed helper pass lost after run: %+v", got)
					}
					if got := s.Get(gated.ID); got == nil || got.Status != wantGate {
						t.Fatalf("gated helper result: %+v, want %s", got, wantGate)
					}
					if tests := ownershipNodesOfKind(s, event.KindTest); len(tests) != 2 {
						t.Fatalf("helper completion duplicated leaves or added a runtime diagnostic: %+v", tests)
					}
					for _, node := range collectNodes(s) {
						if node.Status == event.StatusRunning || node.Status == event.StatusError {
							t.Fatalf("helper run left a running or errored node: %+v", node)
						}
					}
				})
			}
		})
	}
}

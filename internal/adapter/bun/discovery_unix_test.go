//go:build darwin || linux

package bun

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/event"
)

func TestBunNonRegularTestCandidates(t *testing.T) {
	const childRoot = "TT_BUN_SPECIAL_FILE_ROOT"
	if root := os.Getenv(childRoot); root != "" {
		mixed := filepath.Base(root) == "mixed"
		a := New()
		if _, detected := a.Detect(root); detected != mixed {
			t.Fatalf("Detect = %v; want %v", detected, mixed)
		}
		found := make(map[string]bool)
		if err := a.Discover(context.Background(), root, func(e event.Event) { found[e.NodeID] = true }); err != nil {
			t.Fatal(err)
		}
		if mixed {
			if len(found) != 2 || !found["bun:native.test.ts"] || !found["bun:source.ts"] {
				t.Fatalf("regular files and their aliases were not preserved: %v", found)
			}
		} else if len(found) != 0 {
			t.Fatalf("non-regular candidates became runnable files: %v", found)
		}
		for _, name := range []string{"a.test.ts", "b.test.ts", "c.test.ts", "d.test.ts"} {
			writeBunFiles(t, root, map[string]string{"bunfig.toml": "[test]\nroot = '" + name + "'\n"})
			if err := a.Discover(context.Background(), root, func(e event.Event) {
				t.Errorf("explicit non-regular root %q was discovered: %+v", name, e)
			}); err != nil {
				t.Fatalf("explicit non-regular root %q: %v", name, err)
			}
		}
		return
	}
	for _, name := range []string{"special-only", "mixed"} {
		t.Run(name, func(t *testing.T) {
			// Keep the Unix socket address below sockaddr_un's path limit.
			parent, err := os.MkdirTemp("", "tt-bun-fs-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(parent); err != nil {
					t.Error(err)
				}
			})
			root := filepath.Join(parent, name)
			writeBunFiles(t, root, map[string]string{"package.json": "{}"})
			if err := syscall.Mkfifo(filepath.Join(root, "a.test.ts"), 0600); err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("unix", filepath.Join(root, "c.test.ts"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := listener.Close(); err != nil {
					t.Error(err)
				}
			}()
			for alias, target := range map[string]string{"b.test.ts": "a.test.ts", "d.test.ts": "c.test.ts"} {
				if err := os.Symlink(target, filepath.Join(root, alias)); err != nil {
					t.Fatal(err)
				}
			}
			if name == "mixed" {
				writeBunFiles(t, root, map[string]string{
					"native.test.ts": "import 'bun:test';",
					"source.ts":      "import 'bun:test';",
				})
				if err := os.Symlink("source.ts", filepath.Join(root, "z.test.ts")); err != nil {
					t.Fatal(err)
				}
			}
			// A context cannot interrupt a blocking filesystem open. Isolate the
			// adapter in a child so a regression fails without leaking a reader.
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestBunNonRegularTestCandidates$")
			cmd.Env = append(os.Environ(), childRoot+"="+root)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("non-regular discovery did not complete: %v (context: %v)\n%s", err, ctx.Err(), out)
			}
		})
	}
}

func TestBunNonRegularProjectMarkers(t *testing.T) {
	const childRoot = "TT_BUN_SPECIAL_MARKER_ROOT"
	const childMarker = "TT_BUN_SPECIAL_MARKER_NAME"
	const childKind = "TT_BUN_SPECIAL_MARKER_KIND"
	if root := os.Getenv(childRoot); root != "" {
		marker := os.Getenv(childMarker)
		regular := os.Getenv(childKind) == "regular-link"
		a := New()
		if _, detected := a.Detect(root); detected != regular {
			t.Fatalf("Detect = %v; want %v", detected, regular)
		}
		err := a.Discover(context.Background(), root, func(e event.Event) {
			t.Errorf("marker became a runnable test file: %+v", e)
		})
		if marker == "bunfig.toml" && !regular {
			if !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("non-regular configuration error = %v; want invalid file", err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
		return
	}
	for _, marker := range []string{"package.json", "bunfig.toml"} {
		for _, kind := range []string{"fifo", "fifo-link", "regular-link"} {
			t.Run(marker+"/"+kind, func(t *testing.T) {
				root := t.TempDir()
				target := marker
				if kind != "fifo" {
					target = ".marker-target"
				}
				if kind == "regular-link" {
					content := "[test]\n"
					if marker == "package.json" {
						content = `{"scripts":{"test":"bun test"}}`
					}
					writeBunFiles(t, root, map[string]string{target: content})
				} else if err := syscall.Mkfifo(filepath.Join(root, target), 0600); err != nil {
					t.Fatal(err)
				}
				if target != marker {
					if err := os.Symlink(target, filepath.Join(root, marker)); err != nil {
						t.Fatal(err)
					}
				}
				// Isolate blocking opens so a regression can be killed without
				// leaving a filesystem reader running in the test process.
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestBunNonRegularProjectMarkers$")
				cmd.Env = append(os.Environ(), childRoot+"="+root, childMarker+"="+marker, childKind+"="+kind)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("marker discovery did not complete: %v (context: %v)\n%s", err, ctx.Err(), out)
				}
			})
		}
	}
}

func TestBunUnreadableChildKeepsAccessibleSiblings(t *testing.T) {
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{
		"package.json":     "{}",
		"a/hidden.test.ts": "import 'bun:test';",
		"z.test.ts":        "import {test} from 'bun:test'; test('accessible',()=>{});",
	})
	child := filepath.Join(root, "a")
	if err := os.Chmod(child, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(child, 0755); err != nil {
			t.Error(err)
		}
	})
	if _, err := os.ReadDir(child); !errors.Is(err, fs.ErrPermission) {
		if err == nil {
			t.Skip("filesystem permissions do not deny directory access")
		}
		t.Fatal(err)
	}
	a := New()
	if detection, ok := a.Detect(root); !ok || detection.RootDir != root {
		t.Fatalf("unreadable child hid native sibling: %+v, %v", detection, ok)
	}
	var nodes []event.Event
	err := a.Discover(context.Background(), root, func(e event.Event) { nodes = append(nodes, e) })
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("Discover lost child access diagnostic: %v", err)
	}
	if len(nodes) != 1 || nodes[0].NodeID != "bun:z.test.ts" {
		t.Fatalf("unreadable child hid accessible discovery: %+v", nodes)
	}
	if loc, ok := a.Locate("bun:z.test.ts"); !ok || loc.File != identityPath(filepath.Join(root, "z.test.ts")) {
		t.Fatalf("accessible sibling lost source location: %+v, %v", loc, ok)
	}
	if err := walkTestFiles(context.Background(), child, func(string) error {
		t.Fatal("unreadable walk root emitted a file")
		return nil
	}); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("unreadable root error was suppressed: %v", err)
	}
	callbackErr := errors.New("stop discovery callback")
	if err := walkTestFiles(context.Background(), root, func(string) error { return callbackErr }); err != callbackErr {
		t.Fatalf("callback error was replaced by access diagnostic: %v", err)
	}
	visited := 0
	if err := walkTestFiles(context.Background(), root, func(string) error {
		visited++
		return fs.SkipAll
	}); !errors.Is(err, fs.ErrPermission) || visited != 1 {
		t.Fatalf("SkipAll lost partial access diagnostic: %v, visits=%d", err, visited)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := walkTestFiles(ctx, root, func(string) error {
		cancel()
		return nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation was replaced by access diagnostic: %v", err)
	}
}

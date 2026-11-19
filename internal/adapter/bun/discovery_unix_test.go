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
			t.Cleanup(func() { os.RemoveAll(parent) })
			root := filepath.Join(parent, name)
			writeBunFiles(t, root, map[string]string{"package.json": "{}"})
			if err := syscall.Mkfifo(filepath.Join(root, "a.test.ts"), 0600); err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("unix", filepath.Join(root, "c.test.ts"))
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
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

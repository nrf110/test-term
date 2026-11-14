package bun

import (
	"context"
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

func TestRealBunExtensionlessEntrypoints(t *testing.T) {
	requireBun(t)
	for _, factory := range []bool{true, false} {
		t.Run(fmt.Sprintf("cached-helper-%v", factory), func(t *testing.T) {
			// A dotted parent enables Bun's plugin dispatch and masks this gap.
			dir, err := os.MkdirTemp("/tmp", "ttbunowner")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			dir, err = filepath.EvalSymlinks(dir)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(dir, ".") {
				t.Fatalf("fixture must be dot-free: %s", dir)
			}
			release := filepath.Join(dir, "release")
			registration := fmt.Sprintf(`
export function register(path) {
  const name = path.split('/').pop();
  test(name, async () => {
    if (name === 'second') while (!(await Bun.file(%q).exists())) await Bun.sleep(5);
  }, 30000);
}
`, release)
			files := map[string]string{"package.json": "{}", "dist/helper": "import {test} from 'bun:test';\n" + registration}
			for _, target := range []string{"source", "second"} {
				source := "import {register} from './helper'; register(import.meta.path);"
				if !factory {
					source = "const {test} = Bun.jest(import.meta.path);\n" + registration + "\nregister(import.meta.path);"
				}
				files["dist/"+target] = source
			}
			writeBunFiles(t, dir, files)
			for link, target := range map[string]string{"entry.test.ts": "source", "second.test.ts": "second"} {
				if err := os.Symlink(target, filepath.Join(dir, "dist", link)); err != nil {
					t.Fatal(err)
				}
			}
			a, s := New(), engine.New()
			ctx, cancel := context.WithCancel(runContext(t))
			defer cancel()
			if err := a.Discover(ctx, dir, s.Apply); err != nil {
				t.Fatal(err)
			}
			sub := s.Subscribe(1024)
			defer sub.Close()
			done := make(chan error, 1)
			go func() { done <- a.Run(ctx, dir, adapter.Selection{}, s.Apply) }()
			returned := false
			defer func() {
				cancel()
				if !returned {
					select {
					case <-done:
					case <-time.After(5 * time.Second):
						t.Error("ownership run did not stop")
					}
				}
			}()
			var secondID string
			for secondID == "" {
				select {
				case e := <-sub.C:
					if e.Type != event.TypeNodeStarted {
						continue
					}
					n := s.Get(e.NodeID)
					if n == nil || n.Name != "second" {
						continue
					}
					secondID = n.ID
					if n.ParentID != "bun:dist/second" {
						t.Fatalf("wrong live entrypoint owner: %+v", n)
					}
				case err := <-done:
					returned = true
					t.Fatalf("run ended before gated second entry: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			select {
			case err := <-done:
				returned = true
				t.Fatalf("run ended before release: %v", err)
			default:
			}
			if err := os.WriteFile(release, nil, 0600); err != nil {
				t.Fatal(err)
			}
			err = awaitRun(t, done)
			returned = true
			if err != nil {
				t.Fatal(err)
			}
			if sum := s.Summary(); sum.Total != 2 || sum.Passed != 2 || sum.Errored != 0 {
				t.Fatalf("extensionless results: %+v", sum)
			}
			selected := engine.New()
			if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: []string{secondID}}, selected.Apply); err != nil {
				t.Fatal(err)
			}
			if sum := selected.Summary(); sum.Total != 1 || sum.Passed != 1 {
				t.Fatalf("selected extensionless entry: %+v", sum)
			}
			if n := selected.Get(secondID); n == nil || n.Status != event.StatusPass {
				t.Fatalf("selected second entry was omitted: %+v", n)
			}
		})
	}
}

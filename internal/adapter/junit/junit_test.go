package junit

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

func TestGradlePlatform(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "build.gradle"), []byte("test { useJUnitPlatform() }"), 0600); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
printf '%s\n' 'TT_JUNIT {"task":":test","path":["Example"],"className":"demo.Example","suite":true,"phase":"start"}'
printf '%s\n' 'TT_JUNIT {"task":":test","path":["Example","works()"],"className":"demo.Example","phase":"start"}'
if [ "$TT_JUNIT_DISCOVERY" = true ]; then status=SKIPPED; else status=SUCCESS; fi
printf '%s\n' "TT_JUNIT {\"task\":\":test\",\"path\":[\"Example\",\"works()\"],\"className\":\"demo.Example\",\"phase\":\"finish\",\"status\":\"$status\"}"
if [ "$TT_JUNIT_SELECTION" != '{}' ]; then printf '%s' "$TT_JUNIT_SELECTION" > selection; fi
`
	if err := os.WriteFile(filepath.Join(dir, "gradlew"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	a := New()
	if d, ok := a.Detect(dir); !ok || d.RootDir != dir {
		t.Fatalf("detect: %+v %v", d, ok)
	}
	var events []event.Event
	emit := func(e event.Event) { events = append(events, e) }
	if err := a.Discover(context.Background(), dir, emit); err != nil {
		t.Fatal(err)
	}
	var id string
	for _, e := range events {
		if e.NodeKind == event.KindTest {
			id = e.NodeID
		}
		if e.Type == event.TypeNodeFinished {
			t.Fatal("discovery emitted result")
		}
	}
	if id == "" {
		t.Fatal("no discovered test")
	}
	events = nil
	if err := a.Run(context.Background(), dir, adapter.Selection{NodeIDs: []string{id}}, emit); err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.NodeID == id && e.Status == event.StatusPass {
			data, err := os.ReadFile(filepath.Join(dir, "selection"))
			if err != nil || string(data) != `{":test":["demo.Example"]}` {
				t.Fatalf("selection %s: %v", data, err)
			}
			return
		}
	}
	t.Fatalf("no passing result: %+v", events)
}

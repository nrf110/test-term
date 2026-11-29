package playwright

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

func writeSelectionFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func selectionTestIDs(a *Adapter, project, title string) []string {
	var ids []string
	for id, n := range a.nodes {
		if len(n.path) >= 3 && n.path[0] == project && n.path[len(n.path)-1] == title {
			ids = append(ids, id)
		}
	}
	return ids
}

func assertRejectedSelection(t *testing.T, ctx context.Context, a *Adapter, dir, message string, ids ...string) {
	t.Helper()
	var events []event.Event
	err := a.Run(ctx, dir, adapter.Selection{NodeIDs: ids}, func(e event.Event) { events = append(events, e) })
	if err == nil || !strings.Contains(err.Error(), message) {
		t.Fatalf("selected run error = %v, want %q", err, message)
	}
	reported := false
	for _, e := range events {
		if e.Type == event.TypeNodeStarted || e.Type == event.TypeNodeFinished && e.NodeID != runtimeID {
			t.Fatalf("rejected selection executed a test: %+v", e)
		}
		if e.Type == event.TypeNodeFinished && e.NodeID == runtimeID && e.Status == event.StatusError && e.Failure != nil && strings.Contains(e.Failure.Message, message) {
			reported = true
		}
	}
	if !reported {
		t.Fatalf("missing runtime error: %+v", events)
	}
	if _, err := os.Stat(filepath.Join(dir, "ran.txt")); !os.IsNotExist(err) {
		t.Fatalf("rejected selection produced test side effects: stat error = %v", err)
	}
}

func TestRealPlaywrightUnnamedProjectSelection(t *testing.T) {
	dir := realPlaywrightProject(t)
	writeSelectionFile(t, dir, "playwright.config.cjs", `module.exports = { workers: 1, projects: [{repeatEach: 2}, {name: 'named'}] };`)
	writeSelectionFile(t, dir, "sample.spec.cjs", `const {test} = require('@playwright/test'); test('case', () => {});`)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := New()
	if err := a.Discover(ctx, dir, func(event.Event) {}); err != nil {
		t.Fatal(err)
	}
	unnamed := selectionTestIDs(a, "", "case")
	named := selectionTestIDs(a, "named", "case")
	if len(unnamed) != 2 || len(named) != 1 {
		t.Fatalf("discovered unnamed=%v, named=%v", unnamed, named)
	}
	want := make(map[string]bool)
	for _, id := range unnamed {
		want[id] = true
	}
	started := make(map[string]bool)
	if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: unnamed[:1]}, func(e event.Event) {
		if e.Type == event.TypeNodeStarted {
			started[e.NodeID] = true
		}
	}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(started, want) {
		t.Fatalf("started %v, want unnamed project instances %v", started, want)
	}
}

func TestRealPlaywrightSelectionTitleCollision(t *testing.T) {
	dir := realPlaywrightProject(t)
	writeSelectionFile(t, dir, "playwright.config.cjs", `module.exports = { workers: 1 };`)
	const selected = `const {test} = require('@playwright/test');
const fs = require('node:fs');
const marker = require('node:path').join(__dirname, 'ran.txt');
test('same', () => fs.appendFileSync(marker, 'selected\n'));
`
	const collision = selected + `test.describe('same', () => {
  test('nested', () => fs.appendFileSync(marker, 'unrelated\n'));
});`
	writeSelectionFile(t, dir, "sample.spec.cjs", selected)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := New()
	if err := a.Discover(ctx, dir, func(event.Event) {}); err != nil {
		t.Fatal(err)
	}
	ids := selectionTestIDs(a, "", "same")
	if len(ids) != 1 {
		t.Fatalf("discovered matching IDs: %v", ids)
	}

	// Introduce the collision after discovery; checking only cached paths misses it.
	writeSelectionFile(t, dir, "sample.spec.cjs", collision)
	assertRejectedSelection(t, ctx, a, dir, "ambiguous Playwright selection", ids...)
	if nested := selectionTestIDs(a, "", "nested"); len(nested) != 0 {
		t.Fatalf("preflight updated discovered tests: %v", nested)
	}

	// The same failure must hold when the collision was already discovered.
	if err := a.Discover(ctx, dir, func(event.Event) {}); err != nil {
		t.Fatal(err)
	}
	if nested := selectionTestIDs(a, "", "nested"); len(nested) != 1 {
		t.Fatalf("discovered nested IDs: %v", nested)
	}
	assertRejectedSelection(t, ctx, a, dir, "ambiguous Playwright selection", ids...)
}

func TestRealPlaywrightStaleSelection(t *testing.T) {
	dir := realPlaywrightProject(t)
	writeSelectionFile(t, dir, "playwright.config.cjs", `module.exports = { workers: 1 };`)
	const remaining = `const {test} = require('@playwright/test');
const fs = require('node:fs');
const marker = require('node:path').join(__dirname, 'ran.txt');
test('remaining', () => fs.appendFileSync(marker, 'remaining\n'));
`
	writeSelectionFile(t, dir, "sample.spec.cjs", remaining+`test('removed', () => {});`)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := New()
	if err := a.Discover(ctx, dir, func(event.Event) {}); err != nil {
		t.Fatal(err)
	}
	removed := selectionTestIDs(a, "", "removed")
	present := selectionTestIDs(a, "", "remaining")
	if len(removed) != 1 || len(present) != 1 {
		t.Fatalf("discovered removed=%v, remaining=%v", removed, present)
	}
	writeSelectionFile(t, dir, "sample.spec.cjs", remaining)
	assertRejectedSelection(t, ctx, a, dir, "selected Playwright tests not found", removed[0])
	assertRejectedSelection(t, ctx, a, dir, "selected Playwright tests not found", removed[0], present[0])
}

func TestRealPlaywrightSelectionWithDependencies(t *testing.T) {
	dir := realPlaywrightProject(t)
	writeSelectionFile(t, dir, "playwright.config.cjs", `module.exports = { workers: 1, projects: [
  {name: 'setup', testMatch: 'setup.spec.cjs', teardown: 'teardown'},
  {name: 'teardown', testMatch: 'teardown.spec.cjs'},
  {name: 'main', testMatch: 'main.spec.cjs', dependencies: ['setup']}
] };`)
	for _, name := range []string{"setup", "teardown", "main"} {
		writeSelectionFile(t, dir, name+".spec.cjs", `const {test} = require('@playwright/test'); test('case', () => {});`)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := New()
	if err := a.Discover(ctx, dir, func(event.Event) {}); err != nil {
		t.Fatal(err)
	}
	want := make(map[string]bool)
	var selected string
	for _, project := range []string{"setup", "teardown", "main"} {
		ids := selectionTestIDs(a, project, "case")
		if len(ids) != 1 {
			t.Fatalf("discovered %s IDs: %v", project, ids)
		}
		want[ids[0]] = true
		if project == "main" {
			selected = ids[0]
		}
	}
	started := make(map[string]bool)
	if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: []string{selected}}, func(e event.Event) {
		if e.Type == event.TypeNodeStarted {
			started[e.NodeID] = true
		}
	}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(started, want) {
		t.Fatalf("started %v, want %v including dependencies and teardown", started, want)
	}
}

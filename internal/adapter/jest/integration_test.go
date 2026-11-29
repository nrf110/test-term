package jest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
)

func requireRunFixture(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping Jest integration in -short mode")
	}
	dir, err := filepath.Abs("testdata/project")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "node_modules", ".bin", "jest")); err != nil {
		t.Skip("Jest fixture dependencies not installed (npm install in testdata/project)")
	}
	return dir
}

func fixtureProjects(t *testing.T, ctx context.Context, dir string) map[string]string {
	t.Helper()
	projects, err := resolveProjects(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	ids := make(map[string]string, len(projects))
	for _, p := range projects {
		ids[p.Name] = p.ID
	}
	if len(ids) != 2 || ids["alpha"] == "" || ids["beta"] == "" || ids["alpha"] == ids["beta"] {
		t.Fatalf("unexpected fixture projects: %#v", projects)
	}
	return ids
}

func TestRunRealJest(t *testing.T) {
	dir := requireRunFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := New()
	s := engine.New()
	projects := fixtureProjects(t, ctx, dir)
	shared := filepath.Join(dir, "shared.test.cjs")
	alphaOnly := filepath.Join(dir, "alpha.test.cjs")
	broken := filepath.Join(dir, "broken.test.cjs")
	if err := a.Discover(ctx, dir, s.Apply); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alpha", "beta"} {
		if n := s.Get(fileNodeID(projects[name], shared)); n == nil || n.ParentID != projectNodeID(projects[name]) || len(n.Children) != 0 {
			t.Fatalf("discovered shared file in %s = %+v", name, n)
		}
	}
	var events []event.Event
	emit := func(e event.Event) {
		events = append(events, e)
		s.Apply(e)
	}
	if err := a.Run(ctx, dir, adapter.Selection{}, emit); err != nil {
		t.Fatalf("run all: %v", err)
	}
	outer := []string{"math [suite]"}
	nested := []string{"math [suite]", "nested:: group"}
	for _, name := range []string{"alpha", "beta"} {
		p := projects[name]
		checks := []struct {
			id     string
			status event.Status
		}{
			{testNodeID(p, shared, outer, "adds + exactly?"), event.StatusPass},
			{testNodeID(p, shared, outer, "adds + exactly? suffix"), event.StatusPass},
			{testNodeID(p, shared, nested, "fails on purpose"), event.StatusFail},
			{testNodeID(p, shared, nested, "is skipped"), event.StatusSkip},
			{testNodeID(p, shared, nested, "is pending"), event.StatusSkip},
			{testNodeID(p, shared, nested, "table value 2"), event.StatusPass},
			{testNodeID(p, shared, nested, "table value 3"), event.StatusPass},
		}
		for _, check := range checks {
			if n := s.Get(check.id); n == nil || n.Status != check.status {
				t.Errorf("%s test %q = %+v, want %s", name, check.id, n, check.status)
			}
		}
	}
	fail := testNodeID(projects["alpha"], shared, nested, "fails on purpose")
	if n := s.Get(fail); n == nil || n.Failure == nil || n.Failure.Diff == "" || len(n.Failure.Frames) == 0 || n.Failure.Frames[0].File != shared || n.Failure.Frames[0].Line == 0 {
		t.Fatalf("failure details = %+v", n)
	}
	if loc, ok := a.Locate(fail); !ok || loc.File != shared || loc.Line == 0 || loc.Col == 0 {
		t.Errorf("Locate(failure) = %+v, %v", loc, ok)
	}
	diagnostic := diagnosticPrefix + fileNodeID(projects["alpha"], broken)
	if n := s.Get(diagnostic); n == nil || n.Status != event.StatusError || n.Failure == nil || !strings.Contains(n.Failure.Message, "fixture cannot load test suite") {
		t.Fatalf("broken suite diagnostic = %+v", n)
	}
	selected := testNodeID(projects["alpha"], shared, outer, "adds + exactly?")
	started, finished, log := false, false, false
	for _, e := range events {
		if e.NodeID == selected && e.Type == event.TypeNodeStarted {
			started = true
		}
		if e.NodeID == selected && e.Type == event.TypeNodeFinished && started {
			finished = true
		}
		if e.Type == event.TypeOutput && strings.Contains(e.Text, "jest captured output") {
			log = true
		}
	}
	if !finished || !log {
		t.Errorf("missing live start/finish or console log: start=%v finish=%v log=%v", started, finished, log)
	}
	// Same test title appears in both projects and both alpha files, and the
	// selected file also has a longer title with the same metacharacter prefix.
	events = nil
	if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: []string{selected}}, emit); err != nil {
		t.Fatalf("exact rerun: %v", err)
	}
	seen := 0
	for _, e := range events {
		if e.Type != event.TypeNodeFinished {
			continue
		}
		if e.NodeID != selected || e.Status != event.StatusPass {
			t.Errorf("unexpected finished node on exact rerun: %+v", e)
		} else {
			seen++
		}
	}
	if seen != 1 {
		t.Errorf("selected result count = %d, want 1", seen)
	}
	if n := s.Get(fail); n.Status != event.StatusFail || n.Failure == nil {
		t.Errorf("unselected failure was lost: %+v", n)
	}
	// File selection should never use a name pattern or broaden into another file.
	events = nil
	if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: []string{fileNodeID(projects["alpha"], alphaOnly)}}, emit); err != nil {
		t.Fatalf("file rerun: %v", err)
	}
	seen = 0
	for _, e := range events {
		if e.Type == event.TypeNodeFinished {
			id, ok := splitNodeID(e.NodeID)
			if !ok || id.Project != projects["alpha"] || id.File != alphaOnly || e.Status != event.StatusPass {
				t.Errorf("unexpected file rerun result: %+v", e)
			}
			seen++
		}
	}
	if seen != 2 {
		t.Errorf("file rerun result count = %d, want 2", seen)
	}
	events = nil
	failed := s.Resolve(engine.Selection{Failed: true})
	if len(failed) != 3 {
		t.Fatalf("failed selection = %v, want two assertions and one file error", failed)
	}
	if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: failed}, emit); err != nil {
		t.Fatalf("failed-test rerun: %v", err)
	}
	want := make(map[string]bool, len(failed))
	for _, id := range failed {
		want[id] = true
	}
	for _, e := range events {
		if e.Type != event.TypeNodeFinished {
			continue
		}
		if !want[e.NodeID] || !e.Status.Failing() {
			t.Errorf("unexpected failed-rerun result: %+v", e)
		}
		delete(want, e.NodeID)
	}
	if len(want) != 0 {
		t.Errorf("missing failed-rerun results: %v", want)
	}
}

func TestRunRealJestCancellation(t *testing.T) {
	dir := requireRunFixture(t)
	t.Setenv("TEST_TERM_JEST_CANCEL", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	projects := fixtureProjects(t, ctx, dir)
	id := testNodeID(projects["alpha"], filepath.Join(dir, "alpha.test.cjs"), nil, "can cancel")
	a := New()
	s := engine.New()
	started := false
	err := a.Run(ctx, dir, adapter.Selection{NodeIDs: []string{id}}, func(e event.Event) {
		s.Apply(e)
		if e.NodeID == id && e.Type == event.TypeNodeStarted {
			started = true
			cancel()
		}
	})
	if !started || !errors.Is(err, context.Canceled) {
		t.Fatalf("live cancellation = started %v, error %v", started, err)
	}
	if n := s.Get(id); n == nil || n.Status != event.StatusPending {
		t.Errorf("cancelled test = %+v", n)
	}
	if n := s.Get(runtimeID); n != nil {
		t.Errorf("cancellation created runtime error: %+v", n)
	}
}

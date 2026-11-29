package jest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
)

func TestRunRealJestDuplicateAndIndependentFailures(t *testing.T) {
	fixture := requireRunFixture(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(fixture, "node_modules"), filepath.Join(dir, "node_modules")); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"jest.config.cjs": `module.exports = {testMatch: ['<rootDir>/*.test.cjs']};`,
		"duplicates.test.cjs": `describe('suite', () => {
    test.skip('same', () => {});
    test('same', () => expect(1).toBe(2));
});
describe('suite', () => {
    test('same', () => expect(1).toBe(1));
});
test.each([1, 2])('table', n => expect(n).toBe(1));
test('standalone failure', () => expect(1).toBe(2));
`,
		"snapshots.test.cjs": `test('current snapshot', () => expect('kept').toMatchSnapshot());
test('assertion failure', () => expect(1).toBe(2));
`,
		"__snapshots__/snapshots.test.cjs.snap": "// Jest Snapshot v1, https://jestjs.io/docs/snapshot-testing\n\n" +
			"exports[`current snapshot 1`] = `\"kept\"`;\n\n" +
			"exports[`deleted test 1`] = `\"obsolete\"`;\n",
	}
	for name, contents := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	projects, err := resolveProjects(ctx, dir)
	if err != nil || len(projects) != 1 {
		t.Fatalf("resolve projects = %+v, %v", projects, err)
	}
	project := projects[0].ID
	duplicates := filepath.Join(dir, "duplicates.test.cjs")
	snapshots := filepath.Join(dir, "snapshots.test.cjs")
	a := New()
	s := engine.New()
	run := func(ids ...string) error {
		return a.Run(ctx, dir, adapter.Selection{NodeIDs: ids}, s.Apply)
	}
	if err := run(fileNodeID(project, duplicates)); err != nil {
		t.Fatalf("duplicate file run: %v", err)
	}
	checkStatus := func(id string, want event.Status) {
		t.Helper()
		if n := s.Get(id); n == nil || n.Status != want {
			t.Errorf("node %q = %+v, want %s", id, n, want)
		}
	}
	for i, check := range []struct {
		status event.Status
		line   int
	}{
		{event.StatusSkip, 2},
		{event.StatusFail, 3},
		{event.StatusPass, 6},
	} {
		id := testOccurrenceNodeID(project, duplicates, []string{"suite"}, "same", i)
		checkStatus(id, check.status)
		if loc, ok := a.Locate(id); !ok || loc.File != duplicates || loc.Line != check.line || (i != 0 && loc.Col != 5) {
			t.Errorf("duplicate occurrence %d location = %+v, %v", i, loc, ok)
		}
	}
	checkStatus(testNodeID(project, duplicates, nil, "table"), event.StatusPass)
	checkStatus(testOccurrenceNodeID(project, duplicates, nil, "table", 1), event.StatusFail)
	second := testOccurrenceNodeID(project, duplicates, []string{"suite"}, "same", 1)
	if err := run(second); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("duplicate occurrence rerun = %v", err)
	}
	checkStatus(second, event.StatusFail)
	checkStatus(testNodeID(project, duplicates, []string{"suite"}, "same"), event.StatusSkip)
	checkStatus(testOccurrenceNodeID(project, duplicates, []string{"suite"}, "same", 2), event.StatusPass)

	failed := testNodeID(project, duplicates, nil, "standalone failure")
	missing := testNodeID(project, duplicates, nil, "removed test")
	if err := run(failed, missing); err == nil || !strings.Contains(err.Error(), "did not find selected") {
		t.Errorf("missing selection alongside assertion failure = %v", err)
	}
	checkStatus(failed, event.StatusFail)
	if err := run(fileNodeID(project, snapshots)); err == nil || !strings.Contains(err.Error(), "obsolete snapshot") || !strings.Contains(err.Error(), "deleted test 1") {
		t.Errorf("obsolete snapshot alongside assertion failure = %v", err)
	}
	checkStatus(testNodeID(project, snapshots, nil, "current snapshot"), event.StatusPass)
	checkStatus(testNodeID(project, snapshots, nil, "assertion failure"), event.StatusFail)
	checkStatus(runtimeID, event.StatusError)
}

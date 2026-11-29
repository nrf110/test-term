package playwright

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

func realPlaywrightProject(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping Playwright integration in -short mode")
	}
	modules, err := filepath.Abs("testdata/project/node_modules")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(modules, ".bin", "playwright")); err != nil {
		t.Skip("Playwright fixture dependencies not installed (npm install in testdata/project)")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node.js not on PATH")
	}
	dir := t.TempDir()
	if err := os.Symlink(modules, filepath.Join(dir, "node_modules")); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestRealPlaywright(t *testing.T) {
	dir := realPlaywrightProject(t)
	files := map[string]string{
		"playwright.config.cjs": `module.exports = { workers: 2, retries: 1, projects: [{name: 'alpha'}, {name: 'beta'}] };`,
		"sample.spec.cjs": `const {test, expect} = require('@playwright/test');
 test.describe('group', () => {
   test('passes + exactly?', () => { console.log('fixture output'); expect(1).toBe(1); });
   test('passes + exactly? suffix', () => {});
   test('fails', () => { expect(1).toBe(2); });
   test.skip('skips', () => {});
   test('expected failure', () => { test.fail(); expect(1).toBe(2); });
   test('flaky', ({}, info) => { expect(info.retry).toBe(1); });
 });`,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := New()
	var events []event.Event
	emit := func(e event.Event) { events = append(events, e) }
	if err := a.Discover(ctx, dir, emit); err != nil {
		t.Fatal(err)
	}
	ids := make(map[string]string)
	for _, e := range events {
		if e.Type == event.TypeNodeFinished || e.Type == event.TypeNodeStarted {
			t.Fatalf("discovery ran a test: %+v", e)
		}
		if e.NodeKind == event.KindTest {
			n := a.nodes[e.NodeID]
			ids[n.path[0]+"/"+e.Name] = e.NodeID
			if loc, ok := a.Locate(e.NodeID); !ok || loc.Line == 0 || filepath.Base(loc.File) != "sample.spec.cjs" {
				t.Fatalf("Locate(%s): %+v, %v", e.Name, loc, ok)
			}
		}
	}
	if len(ids) != 12 {
		t.Fatalf("discovered %d tests, want 12: %v", len(ids), ids)
	}
	events = nil
	if err := a.Run(ctx, dir, adapter.Selection{}, emit); err != nil {
		t.Fatalf("run all: %v", err)
	}
	results := make(map[string]event.Event)
	output := false
	for _, e := range events {
		if e.Type == event.TypeNodeFinished {
			results[e.NodeID] = e
		}
		if e.Type == event.TypeOutput && strings.Contains(e.Text, "fixture output") {
			output = true
		}
	}
	if !output {
		t.Fatal("missing test output")
	}
	for _, project := range []string{"alpha", "beta"} {
		for name, status := range map[string]event.Status{"passes + exactly?": event.StatusPass, "passes + exactly? suffix": event.StatusPass, "fails": event.StatusFail, "skips": event.StatusSkip, "expected failure": event.StatusPass, "flaky": event.StatusPass} {
			result := results[ids[project+"/"+name]]
			if result.Status != status {
				t.Errorf("%s/%s: %+v, want %s", project, name, result, status)
			}
			if status == event.StatusFail && (result.Failure == nil || !strings.Contains(result.Failure.Message, "Expected: 2") || len(result.Failure.Frames) == 0 || result.Failure.Frames[0].Line == 0) {
				t.Errorf("failure details: %+v", result.Failure)
			}
		}
	}
	selected := ids["alpha/passes + exactly?"]
	events = nil
	if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: []string{selected}}, emit); err != nil {
		t.Fatalf("selected run: %v", err)
	}
	started := false
	for _, e := range events {
		if e.Type == event.TypeNodeStarted {
			started = true
			if e.NodeID != selected {
				t.Errorf("unexpected selected test: %+v", e)
			}
		}
		if e.Type == event.TypeNodeFinished && (e.NodeID != selected || e.Status != event.StatusPass) {
			t.Errorf("unexpected selected result: %+v", e)
		}
	}
	if !started {
		t.Fatal("selected test did not run")
	}
}

func TestRealPlaywrightBrowser(t *testing.T) {
	if os.Getenv("TT_PLAYWRIGHT_BROWSER_TEST") != "1" {
		t.Skip("set TT_PLAYWRIGHT_BROWSER_TEST=1 after installing Chromium with playwright install chromium --only-shell")
	}
	dir := realPlaywrightProject(t)
	config := `module.exports = { workers: 1, projects: [{name: 'chromium', use: {browserName: 'chromium', headless: true}}] };`
	spec := `const {test, expect} = require('@playwright/test');
test('browser interaction', async ({page, browser}) => {
  await page.setContent('<button onclick="this.textContent = \'Clicked\'">Click me</button>');
  await page.getByRole('button').click();
  await expect(page.getByRole('button')).toHaveText('Clicked');
  console.log('browser version: ' + browser.version());
});
test('browser assertion fails', async ({page}) => {
  await page.setContent('<h1>Actual heading</h1>');
  expect(await page.locator('h1').textContent()).toBe('Expected heading');
});`
	for name, content := range map[string]string{"playwright.config.cjs": config, "browser.spec.cjs": spec} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := New()
	ids := make(map[string]string)
	if err := a.Discover(ctx, dir, func(e event.Event) {
		if e.Type == event.TypeNodeDiscovered && e.NodeKind == event.KindTest {
			ids[e.Name] = e.NodeID
		}
	}); err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 {
		t.Fatalf("discovered tests: %v", ids)
	}
	results := make(map[string]event.Event)
	emit := func(e event.Event) {
		if e.Type == event.TypeNodeFinished {
			results[e.NodeID] = e
		}
		if e.Type == event.TypeOutput && strings.Contains(e.Text, "browser version: ") {
			t.Log(strings.TrimSpace(e.Text))
		}
	}
	if err := a.Run(ctx, dir, adapter.Selection{}, emit); err != nil {
		t.Fatal(err)
	}
	passID, failID := ids["browser interaction"], ids["browser assertion fails"]
	if e := results[passID]; e.Status != event.StatusPass {
		t.Fatalf("browser interaction: %+v, failure: %+v", e, e.Failure)
	}
	if e := results[failID]; e.Status != event.StatusFail || e.Failure == nil || !strings.Contains(e.Failure.Message, "Actual heading") {
		t.Fatalf("browser failure: %+v, failure: %+v", e, e.Failure)
	}
	clear(results)
	if err := a.Run(ctx, dir, adapter.Selection{NodeIDs: []string{failID}}, emit); err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[failID].Status != event.StatusFail {
		t.Fatalf("browser failed-test rerun: %+v", results)
	}
}

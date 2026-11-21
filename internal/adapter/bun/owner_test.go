package bun

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/engine"
	"github.com/nrf110/test-term/internal/event"
)

func enterFile(t *testing.T, p *runParser, file string) {
	t.Helper()
	if err := p.beginFile(file); err != nil {
		t.Fatal(err)
	}
}

func TestParserNativeOwnershipSurvivesDelayedSources(t *testing.T) {
	s := engine.New()
	p := newRunParser("/PROJECT", s.Apply)
	p.ownerPrefix = "OWNER:"
	feed(t, p, time.Unix(100, 0),
		`{"method":"Console.messageAdded","params":{"message":{"text":"OWNER:\"/PROJECT/a.test.ts\""}}}`,
		`{"method":"TestReporter.found","params":{"id":1,"name":"helper","line":2,"scriptId":"late"}}`,
		`{"method":"TestReporter.start","params":{"id":1}}`,
		`{"method":"TestReporter.end","params":{"id":1,"status":"pass"}}`,
		`{"method":"Console.messageAdded","params":{"message":{"text":"OWNER:\"/PROJECT/b.test.ts\""}}}`,
		`{"method":"TestReporter.found","params":{"id":2,"name":"helper","line":2,"url":"/PROJECT/support.test.ts"}}`,
		`{"method":"TestReporter.end","params":{"id":2,"status":"fail"}}`,
		`{"method":"Debugger.scriptParsed","params":{"scriptId":"late","url":"/PROJECT/support.ts"}}`)
	for file, source := range map[string]string{"a.test.ts": "support.ts", "b.test.ts": "support.test.ts"} {
		id := "bun:" + file + "::test:helper@2#1"
		n := s.Get(id)
		want := event.StatusPass
		if file == "b.test.ts" {
			want = event.StatusFail
		}
		if n == nil || n.Status != want || n.ParentID != "bun:"+file || n.Location.File != "/PROJECT/"+source || p.files[id] != "/PROJECT/"+file {
			t.Fatalf("entrypoint/source/result changed while resolution was delayed: %+v", n)
		}
	}
	if sum := s.Summary(); sum.Total != 2 || sum.Passed != 1 || sum.Failed != 1 || p.unresolved() {
		t.Fatalf("helper declarations duplicated or lost: %+v", sum)
	}
}

func TestParserDoesNotGuessOwnershipFromSource(t *testing.T) {
	var rec parserRecorder
	p := newRunParser("/PROJECT", rec.emit)
	feed(t, p, time.Now(), `{"method":"TestReporter.found","params":{"id":1,"name":"helper","url":"/PROJECT/support.test.ts","line":2}}`)
	if !p.unresolved() || len(rec.events) != 0 {
		t.Fatal("declaration source was guessed to be a runnable entrypoint")
	}
}

func TestOwnershipControlRecordsPreserveOrdinaryOutput(t *testing.T) {
	const prefix = "__tt_bun_owner_nonce:"
	text := "progress:" + prefix + `"/project/a.test.ts"` + "\ndone\npartial __tt_bun_"
	for split := 0; split <= len(text); split++ {
		var stdout, stderr strings.Builder
		p := newRunParser("/PROJECT", func(event.Event) {})
		p.ownerPrefix = prefix
		r := inspectorRun{parser: p, emit: func(e event.Event) {
			if e.Stream == event.StreamStdout {
				stdout.WriteString(e.Text)
			} else {
				stderr.WriteString(e.Text)
			}
		}}
		r.output(event.StreamStdout, text[:split])
		r.output(event.StreamStdout, text[split:])
		r.output(event.StreamStderr, "stderr "+prefix)
		r.flushOutput()
		if stdout.String() != "progress:done\npartial __tt_bun_" || stderr.String() != "stderr "+prefix {
			t.Fatalf("split %d changed user output: stdout=%q stderr=%q", split, stdout.String(), stderr.String())
		}
	}
	var output strings.Builder
	p := newRunParser("/PROJECT", func(event.Event) {})
	p.ownerPrefix = prefix
	r := inspectorRun{parser: p, emit: func(e event.Event) { output.WriteString(e.Text) }}
	r.output(event.StreamStdout, "unterminated progress")
	if output.String() != "unterminated progress" {
		t.Fatal("ordinary partial-line output was deferred")
	}
}

func TestRealBunOwnershipObserverPreservesPreloadPlugins(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	writeBunFiles(t, dir, map[string]string{
		"bunfig.toml": "[test]\npreload = ['./setup.ts']\n",
		"setup.ts": `import {plugin} from 'bun';
import {readFileSync} from 'node:fs';
globalThis.preloadCount = (globalThis.preloadCount ?? 0) + 1;
console.log('user preload output');
plugin({name:'user-fixture',setup(build){
  build.onResolve({filter:/\.test\.ts$/},()=>{globalThis.userResolvedMain = Bun.main;});
  build.onLoad({filter:/\.test\.ts$/},args=>({contents:readFileSync(args.path,'utf8').replaceAll('PLUGIN_VALUE','42'),loader:'ts'}));
}});
`,
		"a.test.ts": "import {test,expect} from 'bun:test';\ntest('a',()=>{expect(PLUGIN_VALUE).toBe(42);expect(globalThis.preloadCount).toBe(1);expect(globalThis.userResolvedMain).toBe(Bun.main)});\n",
		"b.test.ts": "import {test,expect} from 'bun:test';\ntest('b',()=>{expect(PLUGIN_VALUE).toBe(42);expect(globalThis.preloadCount).toBe(1);expect(globalThis.userResolvedMain).toBe(Bun.main)});\n",
	})
	a := New()
	s := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, dir, s.Apply); err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	if err := a.Run(ctx, dir, adapter.Selection{}, func(e event.Event) {
		s.Apply(e)
		if e.Type == event.TypeOutput {
			output.WriteString(e.Text)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if sum := s.Summary(); sum.Total != 2 || sum.Passed != 2 || sum.Errored != 0 {
		t.Fatalf("observer interfered with native preloads/plugins: %+v\n%s", sum, output.String())
	}
	if !strings.Contains(output.String(), "user preload output") || strings.Contains(output.String(), "__tt_bun_owner_") {
		t.Fatalf("observer changed visible user output:\n%s", output.String())
	}
}

func TestRealBunOwnershipObserverSurvivesPluginResets(t *testing.T) {
	requireBun(t)
	dir := ownershipProject(t)
	writeBunFiles(t, dir, map[string]string{
		"bunfig.toml": "[test]\npreload = ['./setup.ts']\n",
		"setup.ts": `import {plugin} from 'bun';
plugin({name:'must-be-cleared',setup(build){
  build.onResolve({filter:/\.test\.ts$/},()=>{throw new Error('project plugin was not cleared')});
}});
globalThis.resetReturn = plugin.clearAll();
plugin.clearAll();
`,
		"a.test.ts": "import {test,expect} from 'bun:test';\ntest('a',()=>{expect(globalThis.resetReturn).toBeUndefined();expect(Bun.plugin.clearAll()).toBeUndefined()});\n",
		"b.test.ts": "import {test,expect} from 'bun:test';\ntest('b',()=>{expect(globalThis.resetReturn).toBeUndefined();expect(Bun.plugin.clearAll()).toBeUndefined()});\n",
	})
	a := New()
	s := engine.New()
	ctx := runContext(t)
	if err := a.Discover(ctx, dir, s.Apply); err != nil {
		t.Fatal(err)
	}
	aID, bID := "bun:a.test.ts::test:a@2#1", "bun:b.test.ts::test:b@2#1"
	for _, selection := range []adapter.Selection{{}, {NodeIDs: []string{aID}}, {NodeIDs: []string{bID}}} {
		var started []string
		if err := a.Run(ctx, dir, selection, func(e event.Event) {
			s.Apply(e)
			if e.Type == event.TypeNodeStarted {
				started = append(started, e.NodeID)
			}
		}); err != nil {
			t.Fatal(err)
		}
		if len(selection.NodeIDs) == 0 {
			if len(started) != 2 {
				t.Fatalf("plugin reset lost native tests: %v", started)
			}
		} else if len(started) != 1 || started[0] != selection.NodeIDs[0] {
			t.Fatalf("selected native entrypoint changed after plugin reset: %v", started)
		}
		if sum := s.Summary(); sum.Total != 2 || sum.Passed != 2 || sum.Errored != 0 {
			t.Fatalf("plugin reset duplicated or lost native results: %+v", sum)
		}
		for _, name := range []string{"a", "b"} {
			id := "bun:" + name + ".test.ts::test:" + name + "@2#1"
			n := s.Get(id)
			if n == nil || n.ParentID != "bun:"+name+".test.ts" || n.Location == nil || n.Location.File != filepath.Join(dir, name+".test.ts") {
				t.Fatalf("plugin reset changed entrypoint/source identity: %+v", n)
			}
		}
	}
}

func TestRealBunGlobalTeardownCompletion(t *testing.T) {
	requireBun(t)
	t.Setenv("CI", "false")
	for _, tc := range []struct {
		name      string
		firstExit bool
		lastExit  bool
	}{
		{name: "normal"},
		{name: "first preload exits", firstExit: true},
		{name: "last preload exits", lastExit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := ownershipProject(t)
			hook := func(label string, exit bool) string {
				body := `console.log("` + label + `");`
				if exit {
					body += `process.exit(0);`
				}
				return `import {afterAll} from "bun:test"; afterAll(()=>{` + body + `});`
			}
			writeBunFiles(t, dir, map[string]string{
				"bunfig.toml": "[test]\npreload=['./first.ts','./last.ts']\n",
				"first.ts":    hook("FIRST-GLOBAL-DONE", tc.firstExit),
				"last.ts":     hook("LAST-GLOBAL-DONE", tc.lastExit),
				"focus.test.ts": `import {describe,test,afterAll} from "bun:test";
describe.only("empty",()=>{});
test("excluded",()=>{throw new Error("must not run");});
afterAll(()=>console.log("LOCAL-DONE"));
`,
			})
			s := engine.New()
			var stdout strings.Builder
			err := New().Run(runContext(t), dir, adapter.Selection{}, func(e event.Event) {
				s.Apply(e)
				if e.Type == event.TypeOutput && e.Stream == event.StreamStdout {
					stdout.WriteString(e.Text)
				}
			})
			if tc.firstExit || tc.lastExit {
				if err == nil || !strings.Contains(err.Error(), "reading Bun final report") {
					t.Fatalf("early global teardown exit hid lost results: %v", err)
				}
				if n := s.Get(runtimeID); n == nil || n.Status != event.StatusError || n.Failure == nil {
					t.Fatalf("early global teardown exit lacks diagnostic: %+v", n)
				}
				if n := named(t, s, "excluded"); n.Status == event.StatusPass || n.Status == event.StatusSkip || n.Status == event.StatusRunning {
					t.Fatalf("incomplete run fabricated excluded outcome: %+v", n)
				}
				return
			}
			if err != nil {
				t.Fatalf("normal global teardown failed: %v", err)
			}
			if n := s.Get(runtimeID); n != nil {
				t.Fatalf("normal empty focus manufactured diagnostic: %+v", n)
			}
			if n := named(t, s, "excluded"); n.Status != event.StatusSkip || n.Failure != nil {
				t.Fatalf("normal empty focus lost excluded declaration: %+v", n)
			}
			output := stdout.String()
			local, first, last := strings.Index(output, "LOCAL-DONE"), strings.Index(output, "FIRST-GLOBAL-DONE"), strings.Index(output, "LAST-GLOBAL-DONE")
			if local < 0 || first <= local || last <= first || strings.Count(output, "FIRST-GLOBAL-DONE") != 1 || strings.Count(output, "LAST-GLOBAL-DONE") != 1 {
				t.Fatalf("observer changed project teardown ordering or repetition: %q", output)
			}
		})
	}
}

func TestRealBunObserverPreservesCoverageThresholds(t *testing.T) {
	requireBun(t)
	for _, uncovered := range []bool{false, true} {
		t.Run(map[bool]string{false: "covered", true: "uncovered"}[uncovered], func(t *testing.T) {
			dir := ownershipProject(t)
			source := "export function double(x:number){return x*2;}\n"
			if uncovered {
				source += "export function unused(){return 0;}\n"
			}
			writeBunFiles(t, dir, map[string]string{
				"bunfig.toml": "[test]\ncoverage=true\ncoverageThreshold=1\ncoverageSkipTestFiles=false\n",
				"math.ts":     source,
				"math.test.ts": `import {test,expect} from "bun:test";
import {double} from "./math";
test("double",()=>expect(double(2)).toBe(4));
`,
			})
			s := engine.New()
			err := New().Run(runContext(t), dir, adapter.Selection{}, s.Apply)
			if uncovered {
				if err == nil {
					t.Fatal("observer suppressed a real coverage threshold failure")
				}
				if n := s.Get(runtimeID); n == nil || n.Status != event.StatusError || n.Failure == nil {
					t.Fatalf("coverage failure lacks visible diagnostic: %+v", n)
				}
			} else if err != nil {
				t.Fatalf("observer changed fully covered project outcome: %v", err)
			}
			if n := named(t, s, "double"); n.Status != event.StatusPass || n.Failure != nil {
				t.Fatalf("coverage handling overwrote completed test: %+v", n)
			}
		})
	}
}

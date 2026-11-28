package bun

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/event"
)

func writeBunFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, contents := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func bunScriptPackage(t *testing.T, command string) string {
	t.Helper()
	contents, err := json.Marshal(map[string]any{"scripts": map[string]string{"test:native": command}})
	if err != nil {
		t.Fatal(err)
	}
	return string(contents)
}

func TestDetectBunScripts(t *testing.T) {
	cases := []struct {
		command string
		want    bool
	}{
		{"bun test", true},
		{"bun test --coverage", true},
		{"prepare; bun test", true},
		{"prepare && bun test", true},
		{"prepare || bun test", true},
		{"MODE=test BUN_DEBUG=0 bun test", true},
		{"MODE= bun test", true},
		{`MODE="with spaces" bun test`, true},
		{"env MODE=test bun test", true},
		{"MODE=test env OTHER=yes bun test", true},
		{`env MODE='with spaces; && ||' bun test`, true},
		{`MODE="say \"hello\"" env OTHER='it is fine' bun test`, true},
		{`MODE=with\ spaces bun test`, true},
		{"prepare\nbun test", true},
		{"bun \\\n test", true},
		{"# bun test is not a command\nbun test", true},
		{"prepare && # comment; bun run test\n bun test", true},
		{`echo "Use npm test; bun test is unsupported" && vitest --run`, false},
		{`echo 'Use npm test; bun test is unsupported' && vitest --run`, false},
		{`echo "escaped quote: \"; bun test" && vitest --run`, false},
		{`echo "literal && bun test"`, false},
		{`echo 'literal || bun test'`, false},
		{`echo literal\; bun test`, false},
		{`vitest --run # try this; bun test`, false},
		{"# example: bun test\nvitest --run", false},
		{"bun\ntest", false},
		{`echo MODE="with spaces" bun test`, false},
		{`MODE="literal; bun test" vitest --run`, false},
		{`env MODE='literal && bun test' vitest --run`, false},
		{"bun run test", false},
		{"echo bun test", false},
		{"bunx vitest", false},
		{"bun test:unit", false},
		{"notbun test", false},
		{"vitest --run", false},
	}
	for _, tc := range cases {
		t.Run(tc.command, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{"package.json": bunScriptPackage(t, tc.command)})
			got, ok := New().Detect(root)
			if ok != tc.want || ok && got.RootDir != root {
				t.Fatalf("Detect = %+v, %v; want detected=%v at %s", got, ok, tc.want, root)
			}
		})
	}
}

func TestDetectBunScriptPropertyCase(t *testing.T) {
	cases := []struct {
		name string
		pkg  string
		want bool
	}{
		{"uppercase only", `{"SCRIPTS":{"test":"bun test"}}`, false},
		{"uppercase after lowercase", `{"scripts":{"test":"vitest --run"},"SCRIPTS":{"example":"bun test"}}`, false},
		{"uppercase before lowercase", `{"SCRIPTS":{"example":"bun test"},"scripts":{"test":"vitest --run"}}`, false},
		{"unrelated uppercase type", `{"scripts":{"test":"bun test"},"SCRIPTS":42}`, true},
		{"lowercase remains independent", `{"SCRIPTS":{"test":"vitest --run"},"scripts":{"test":"bun test"}}`, true},
		{"unrelated numeric script", `{"scripts":{"test":"bun test","build":42}}`, true},
		{"unrelated object script", `{"scripts":{"test":"bun test","build":{"command":"vite"}}}`, true},
		{"non-string scripts are not evidence", `{"scripts":{"test":42,"build":["bun test"]}}`, false},
		{"empty script name is ignored", `{"scripts":{"":"bun test","test":"vitest --run"}}`, false},
		{"empty name does not hide native script", `{"scripts":{"":"vitest --run","test":"bun test"}}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json": tc.pkg,
				"a.test.ts":    `export const value = 1;`,
			})
			got, ok := New().Detect(root)
			if ok != tc.want || ok && got.RootDir != root {
				t.Fatalf("Detect = %+v, %v; want detected=%v at %s", got, ok, tc.want, root)
			}
		})
	}
}

func TestDetectBunImports(t *testing.T) {
	for _, source := range []string{
		`import { test, expect } from "bun:test";`,
		"import\n{ test }\nfrom\n'bun:test';",
		`import * as tests from "bun:test";`,
		`import tests from "bun:test";`,
		`import tests, { test } from "bun:test";`,
		`import type { TestOptions } from "bun:test";`,
		`import "bun:test";`,
		`export { test } from "bun:test";`,
		`export * from "bun:test";`,
		`const tests = import("bun:test");`,
		"const tests = require(\n'bun:test'\n);",
		`import{test}from"bun:test";`,
		`export{test}from"bun:test";`,
	} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{"native_test.mts": source})
			got, ok := New().Detect(root)
			if !ok || got.RootDir != root {
				t.Fatalf("standalone import Detect = %+v, %v; want %s", got, ok, root)
			}
		})
	}
}

func TestDetectBunNativeEvidence(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  bool
	}{
		{"test table", map[string]string{"bunfig.toml": "[test]\n"}, true},
		{"configured test table", map[string]string{"bunfig.toml": "[test]\nroot = 'tests'\n"}, true},
		{"malformed package with import", map[string]string{"package.json": "{", "math.test.ts": `import {test} from 'bun:test'`}, true},
		{"malformed bunfig with script", map[string]string{"bunfig.toml": "[test", "package.json": `{"scripts":{"test":"bun test"}}`}, true},
		{"lockfile package manager vitest", map[string]string{
			"bun.lock": "{}", "bun.lockb": "lock", "package.json": `{"packageManager":"bun@1.3.5","devDependencies":{"vitest":"*","@types/bun":"*"},"scripts":{"test":"bun run test"}}`,
			"math.test.ts": `import {test} from 'vitest'`,
		}, false},
		{"vitest script with quoted bun command", map[string]string{
			"package.json": `{"devDependencies":{"vitest":"*"},"scripts":{"test":"echo 'Use npm test; bun test is unsupported' && vitest --run"}}`,
			"math.test.ts": `import { test } from 'vitest'; test('case', () => {});`,
		}, false},
		{"vitest source with commented bun import", map[string]string{
			"package.json": `{"devDependencies":{"vitest":"*"},"scripts":{"test":"vitest --run"}}`,
			"math.test.ts": "// import {test} from 'bun:test'\nimport {test} from 'vitest'; test('case', () => {});",
		}, false},
		{"bare bunfig", map[string]string{"bunfig.toml": "telemetry = false\n", "math.test.ts": "test('generic', () => {})"}, false},
		{"malformed bunfig alone", map[string]string{"bunfig.toml": "[test"}, false},
		{"malformed package alone", map[string]string{"package.json": "{\"scripts\": \"bun test\""}, false},
		{"module mention", map[string]string{"math.test.ts": `const label = "bun:test";`}, false},
		{"non-test source import", map[string]string{"main.ts": `import {test} from 'bun:test'`}, false},
		{"empty", map[string]string{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, tc.files)
			got, ok := New().Detect(root)
			if ok != tc.want || ok && got.RootDir != root {
				t.Fatalf("Detect = %+v, %v; want %v at %s", got, ok, tc.want, root)
			}
		})
	}
}

func TestDetectBunPackageJSONExtensions(t *testing.T) {
	cases := []struct {
		name, manifest string
		want           bool
	}{
		{"trailing commas", `{"scripts":{"test":"bun test",},}`, true},
		{"leading manifest before another object", `{"scripts":{"test":"bun test"}} {}`, true},
		{"leading manifest with native extensions before another value", `{'scripts':{'test':'bun test',},} []`, true},
		{"lookahead object ignores unterminated nested string", `{"scripts":{"test":"bun test"}} {"unused":"`, true},
		{"lookahead object ignores unterminated nested comment", `{"scripts":{"test":"bun test"}} { /*`, true},
		{"lookahead array ignores unterminated nested string", `{"scripts":{"test":"bun test"}} ["`, true},
		{"lookahead numeric token before plus", `{"scripts":{"test":"bun test"}} 1+`, true},
		{"lookahead fraction before malformed string", `{"scripts":{"test":"bun test"}} .5"`, true},
		{"lookahead exponent before malformed comment", `{"scripts":{"test":"bun test"}} 1e+2/*`, true},
		{"lookahead radix before operator", `{"scripts":{"test":"bun test"}} 0x10+`, true},
		{"lookahead octal before decimal point", `{"scripts":{"test":"bun test"}} 077.5`, true},
		{"lookahead malformed exponent", `{"scripts":{"test":"bun test"}} 1e+`, false},
		{"lookahead malformed radix", `{"scripts":{"test":"bun test"}} 0b102+`, false},
		{"lookahead malformed separator", `{"scripts":{"test":"bun test"}} 1_+`, false},
		{"lookahead adjacent identifier", `{"scripts":{"test":"bun test"}} 1name+`, false},
		{"lookahead adjacent Unicode identifier", `{"scripts":{"test":"bun test"}} 1λ+`, false},
		{"operator inside leading manifest is invalid", `{"unused":1+,"scripts":{"test":"bun test"}}`, false},
		{"lookahead unterminated string is invalid", `{"scripts":{"test":"bun test"}} "`, false},
		{"lookahead unterminated comment is invalid", `{"scripts":{"test":"bun test"}} /*`, false},
		{"lookahead malformed escape is invalid", `{"scripts":{"test":"bun test"}} "\q"`, false},
		{"lookahead string ignores following malformed input", `{"scripts":{"test":"bun test"}} "complete" /*`, true},
		{"lookahead object after comments ignores malformed contents", `{"scripts":{"test":"bun test"}} /* complete */ { "`, true},
		{"leading nested objects retain separators", `{"unused":[{},{}],"scripts":{"test":"bun test"}} { /*`, true},
		{"trailing manifest cannot supply scripts", `{} {"scripts":{"test":"bun test"}}`, false},
		{"trailing manifest cannot override first scripts", `{"scripts":{"test":"vitest"}} {"scripts":{"test":"bun test"}}`, false},
		{"malformed leading manifest is not completed", `{"scripts":{"test":"bun test"},oops} {}`, false},
		{"line comments", "{// native tests\n\"scripts\":{\"test\":\"bun test\"}}", true},
		{"block comments", `{/* native tests */"scripts":{"test":"bun test"}}`, true},
		{"leading BOM", "\xef\xbb\xbf{\"scripts\":{\"test\":\"bun test\"}}", true},
		{"combined extensions", "\xef\xbb\xbf{/* scripts */\"scripts\":{\"test\":\"bun test\",// trailing\n},}", true},
		{"single quoted keys and values", `{'scripts':{'test':'bun test'}}`, true},
		{"single quoted value with double quotes", `{'scripts':{'test':'printf "%s" "ready"; bun test'}}`, true},
		{"single quoted value with escaped double quotes", `{'scripts':{'test':'printf "%s" \"ready\"; bun test'}}`, true},
		{"single quoted value with unicode apostrophes", `{'scripts':{'test':'printf "%s" \u0027ready\u0027; bun test'}}`, true},
		{"single quoted command example", `{'scripts':{'test':'printf "%s" "bun test"'}}`, false},
		{"unsupported escaped apostrophe", `{'scripts':{'test':'echo \'ready\'; bun test'}}`, false},
		{"unterminated single quoted value", `{'scripts':{'test':'bun test}}`, false},
		{"nbsp whitespace", "{\u00a0\"scripts\":{\"test\":\"bun test\"}}", true},
		{"unicode line comment terminator", "{// native\u2028\"scripts\":{\"test\":\"bun test\"}}", true},
		{"unicode paragraph comment terminator", "{// native\u2029\"scripts\":{\"test\":\"bun test\"}}", true},
		{"unicode trivia preserves strings", "{\u00a0\"description\":\"/*\u2028//\u00a0*/\",\"scripts\":{'test':'bun test',},}", true},
		{"hex escaped command", `{"scripts":{"native":"bun\x20test"}}`, true},
		{"hex escaped scripts key", `{"scr\x69pts":{"native":"bun test"}}`, true},
		{"vertical escape in metadata", `{"description":"\v","scripts":{"test":"bun test"}}`, true},
		{"single quoted hex escape", `{'scripts':{'test':'bun\x20test'}}`, true},
		{"decoded command example stays quoted", `{"scripts":{"test":"printf '%s' 'bun\x20test'"}}`, false},
		{"escaped backslash stays literal", `{"scripts":{"test":"bun\\x20test"}}`, false},
		{"invalid short hex escape", `{"scripts":{"test":"bun\x2test"}}`, false},
		{"invalid identity escape", `{"description":"\a","scripts":{"test":"bun test"}}`, false},
		{"hexadecimal metadata", `{"unused":0x10,"scripts":{"test":"bun test"}}`, true},
		{"binary metadata", `{"unused":0b10,"scripts":{"test":"bun test"}}`, true},
		{"octal metadata", `{"unused":0o10,"scripts":{"test":"bun test"}}`, true},
		{"leading decimal point", `{"unused":.5,"scripts":{"test":"bun test"}}`, true},
		{"trailing decimal point", `{"unused":1.,"scripts":{"test":"bun test"}}`, true},
		{"numeric separator", `{"unused":1_000,"scripts":{"test":"bun test"}}`, true},
		{"negative radix literal", `{"unused":-0x10,"scripts":{"test":"bun test"}}`, true},
		{"space after numeric minus", `{"unused":- 1,"scripts":{"test":"bun test"}}`, true},
		{"newline after numeric minus", "{\"unused\":-\n1,\"scripts\":{\"test\":\"bun test\"}}", true},
		{"comment after numeric minus", `{"unused":-/* gap */1,"scripts":{"test":"bun test"}}`, true},
		{"line comment after numeric minus", "{\"unused\":-// gap\u2028 1,\"scripts\":{\"test\":\"bun test\"}}", true},
		{"unicode trivia after numeric minus", "{\"unused\":-\u00a0\ufeff1,\"scripts\":{\"test\":\"bun test\"}}", true},
		{"radix after numeric minus trivia", `{"unused":-/* gap */0x10,"scripts":{"test":"bun test"}}`, true},
		{"fraction after numeric minus trivia", `{"unused":- /* gap */ .5,"scripts":{"test":"bun test"}}`, true},
		{"unterminated minus comment", `{"unused":-/* gap,"scripts":{"test":"bun test"}}`, false},
		{"minus without operand", `{"unused":- /* gap */,"scripts":{"test":"bun test"}}`, false},
		{"duplicate minus is not a number", `{"unused":- -1,"scripts":{"test":"bun test"}}`, false},
		{"upper radix prefix", `{"unused":0XfF,"scripts":{"test":"bun test"}}`, true},
		{"wide radix integer", `{"unused":0xFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF,"scripts":{"test":"bun test"}}`, true},
		{"legacy octal integer", `{"unused":077,"scripts":{"test":"bun test"}}`, true},
		{"non-octal leading zero", `{"unused":08,"scripts":{"test":"bun test"}}`, true},
		{"non-octal fraction and exponent", `{"unused":09.e2,"scripts":{"test":"bun test"}}`, true},
		{"separated fraction and exponent", `{"unused":1.2_3e4_5,"scripts":{"test":"bun test"}}`, true},
		{"numeric script entry is not a command", `{"scripts":{"test":0x10}}`, false},
		{"numeric entry does not hide command", `{"scripts":{"other":0x10,"test":"bun test"}}`, true},
		{"invalid radix digit", `{"unused":0b102,"scripts":{"test":"bun test"}}`, false},
		{"invalid radix separator", `{"unused":0x_FF,"scripts":{"test":"bun test"}}`, false},
		{"invalid adjacent separators", `{"unused":1__2,"scripts":{"test":"bun test"}}`, false},
		{"invalid trailing separator", `{"unused":1_,"scripts":{"test":"bun test"}}`, false},
		{"invalid leading zero separator", `{"unused":0_7,"scripts":{"test":"bun test"}}`, false},
		{"invalid fraction separator", `{"unused":1._2,"scripts":{"test":"bun test"}}`, false},
		{"invalid exponent separator", `{"unused":1e_2,"scripts":{"test":"bun test"}}`, false},
		{"legacy octal cannot have exponent", `{"unused":001e2,"scripts":{"test":"bun test"}}`, false},
		{"legacy octal cannot have fraction", `{"unused":00.5,"scripts":{"test":"bun test"}}`, false},
		{"invalid legacy prefix with decimal digit fraction", `{"unused":078.1,"scripts":{"test":"bun test"}}`, false},
		{"invalid legacy prefix with decimal digit exponent", `{"unused":078e2,"scripts":{"test":"bun test"}}`, false},
		{"negative legacy prefix fraction", `{"unused":-079.5,"scripts":{"test":"bun test"}}`, false},
		{"decimal leading zero fraction remains valid", `{"unused":08.5,"scripts":{"test":"bun test"}}`, true},
		{"first scripts property is native", `{"scripts":{"test":"bun test"},"scripts":{"test":"echo NOT_NATIVE"}}`, true},
		{"first scripts property is nonnative", `{"scripts":{"test":"echo NOT_NATIVE"},"scripts":{"test":"bun test"}}`, false},
		{"first scripts property with extensions", `{'scripts':{'test':'bun test'},/* later */"scripts":{"test":"echo NOT_NATIVE"},}`, true},
		{"script names retain native last value", `{"scripts":{"test":"bun test","test":"echo NOT_NATIVE"}}`, false},
		{"null duplicate retains command", `{"scripts":{"test":"bun test","test":null}}`, true},
		{"numeric duplicate retains command", `{"scripts":{"test":"bun test","test":42}}`, true},
		{"boolean duplicate retains command", `{"scripts":{"test":"bun test","test":false}}`, true},
		{"object duplicate retains command", `{"scripts":{"test":"bun test","test":{}}}`, true},
		{"array duplicate retains command", `{"scripts":{"test":"bun test","test":[]}}`, true},
		{"empty duplicate retains command", `{"scripts":{"test":"bun test","test":""}}`, true},
		{"last usable duplicate still overrides", `{"scripts":{"test":"bun test","test":null,"test":"echo NOT_NATIVE","test":""}}`, false},
		{"last usable duplicate enables command", `{"scripts":{"test":"echo NOT_NATIVE","test":false,"test":"bun test","test":null}}`, true},
		{"whitespace command is not empty", `{"scripts":{"test":"bun test","test":" "}}`, false},
		{"only unusable duplicates", `{"scripts":{"test":null,"test":""}}`, false},
		{"non-object manifest", `["bun test"]`, false},
		{"trailing array comma", `{"files":["helper.ts",],"scripts":{"test":"bun test",},}`, true},
		{"comments around trailing commas", `{"scripts":{"test":"bun test",/* trailing */},/* root */}`, true},
		{"comma in empty array", `{"unused":[,],"scripts":{"test":"bun test"}}`, false},
		{"comma in empty object", `{"unused":{,},"scripts":{"test":"bun test"}}`, false},
		{"comma after missing property value", `{"unused":{"field":,},"scripts":{"test":"bun test"}}`, false},
		{"comment before empty array comma", `{"unused":[/* empty */,],"scripts":{"test":"bun test"}}`, false},
		{"comment after empty object comma", `{"unused":{,/* empty */},"scripts":{"test":"bun test"}}`, false},
		{"nested empty array comma", `{"unused":[{},[,]],"scripts":{"test":"bun test"}}`, false},
		{"leading array comma", `{"unused":[,1],"scripts":{"test":"bun test"}}`, false},
		{"leading object comma", `{"unused":{,"field":1},"scripts":{"test":"bun test"}}`, false},
		{"primitive trailing array comma", `{"unused":[true,false,null,],"scripts":{"test":"bun test"}}`, true},
		{"nested empty containers before trailing comma", `{"unused":[{},[],],"scripts":{"test":"bun test"}}`, true},
		{"comment-shaped string", `{"url":"https://example.test/*literal*/","scripts":{"test":"bun test"},}`, true},
		{"escaped quotes stay quoted", `{"scripts":{"test":"printf '%s' \"// bun test /*\"; printf done"},}`, false},
		{"quoted command stays opaque", `{"scripts":{"test":"printf '%s' 'bun test'"},}`, false},
		{"commented script is not evidence", `{"scripts":{"test":"printf done"}/* "scripts":{"test":"bun test"} */}`, false},
		{"keys remain case sensitive", `{/* native-shaped */"Scripts":{"test":"bun test"},}`, false},
		{"non-string script does not suppress native script", `{"scripts":{"other":false,"test":"bun test",},}`, true},
		{"unterminated block comment", `{"scripts":{"test":"bun test"}}/*`, false},
		{"unterminated string", `{"scripts":{"test":"bun test},}`, false},
		{"comments cannot join numeric tokens", `{"version":1/* gap */2,"scripts":{"test":"bun test"}}`, false},
		{"comments cannot join string tokens", `{"scripts":{"test":"bun "/* gap */"test"}}`, false},
		{"multiple trailing commas", `{"scripts":{"test":"bun test",,}}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json":   tc.manifest,
				"helper.ts":      `export {test} from "bun:test";`,
				"native.test.ts": `import {test} from "./helper";test("native",()=>{});`,
			})
			detection, ok := New().Detect(root)
			if ok != tc.want || ok && detection.RootDir != root {
				t.Fatalf("Detect = %+v, %v; want detected=%v at %s", detection, ok, tc.want, root)
			}
		})
	}
}

func TestDetectBunNearestBoundary(t *testing.T) {
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{
		"package.json":                   bunScriptPackage(t, "bun test"),
		"native/package.json":            bunScriptPackage(t, "bun test"),
		"native/src/nested/placeholder":  "",
		"other/package.json":             `{"scripts":{"test":"vitest"}}`,
		"other/src/nested/placeholder":   "",
		"configured/bunfig.toml":         "telemetry = false\n",
		"configured/nested/placeholder":  "",
		"without-boundary/nested/unused": "",
	})
	for _, tc := range []struct {
		path string
		want string
	}{
		{"native/src/nested", filepath.Join(root, "native")},
		{"without-boundary/nested", root},
		{"other/src/nested", ""},
		{"configured/nested", ""},
	} {
		t.Run(tc.path, func(t *testing.T) {
			got, ok := New().Detect(filepath.Join(root, tc.path))
			if ok != (tc.want != "") || ok && got.RootDir != tc.want {
				t.Fatalf("Detect = %+v, %v; want root %q", got, ok, tc.want)
			}
		})
	}
}

func TestBunWalkerExclusionsAndExplicitRoot(t *testing.T) {
	for _, name := range []string{"node_modules", "vendor", "testdata", "dist", "build", "coverage", ".hidden"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json":                        "{}",
				filepath.Join(name, "native.test.ts"): `import {test} from 'bun:test'`,
			})
			if detection, ok := New().Detect(root); ok {
				t.Fatalf("nested excluded import detected: %+v", detection)
			}
			var events []event.Event
			if err := New().Discover(context.Background(), root, func(e event.Event) { events = append(events, e) }); err != nil {
				t.Fatal(err)
			}
			if len(events) != 0 {
				t.Fatalf("excluded files discovered: %+v", events)
			}
			// An explicitly supplied excluded directory is still a valid walk root.
			explicit := filepath.Join(root, name)
			if err := New().Discover(context.Background(), explicit, func(e event.Event) { events = append(events, e) }); err != nil {
				t.Fatal(err)
			}
			if len(events) != 1 || events[0].NodeID != "bun:native.test.ts" {
				t.Fatalf("explicit walk root = %+v", events)
			}
		})
	}
}

func TestDiscoverBunFilesAndLocations(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{"plain.ts": "", "wrong.test.json": "", "suffix.test.ts.bak": ""}
	want := make(map[string]bool)
	for _, suffix := range []string{".test", "_test", ".spec", "_spec"} {
		for _, extension := range []string{"js", "jsx", "ts", "tsx", "mjs", "cjs", "mts", "cts"} {
			name := "nested/case" + suffix + "." + extension
			files[name] = "throw new Error('discovery must never execute this')"
			want["bun:"+name] = true
		}
	}
	files["name::with space.test.ts"] = ""
	want["bun:name%3A%3Awith space.test.ts"] = true
	writeBunFiles(t, root, files)
	a := New()
	seen := make(map[string]bool)
	err := a.Discover(context.Background(), root, func(e event.Event) {
		if !want[e.NodeID] || seen[e.NodeID] {
			t.Errorf("unexpected or repeated node: %+v", e)
		}
		seen[e.NodeID] = true
		if e.Type != event.TypeNodeDiscovered || e.NodeKind != event.KindFile || e.ParentID != "" {
			t.Errorf("not a root file: %+v", e)
		}
		if e.Location == nil || !filepath.IsAbs(e.Location.File) {
			t.Fatalf("not an absolute source location: %+v", e)
		}
		if loc, ok := a.Locate(e.NodeID); !ok || loc != *e.Location {
			t.Errorf("Locate = %+v, %v; want %+v", loc, ok, e.Location)
		}
		if a.files[e.NodeID] != e.Location.File {
			t.Errorf("containing file for %q = %q; want %q", e.NodeID, a.files[e.NodeID], e.Location.File)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("discovered IDs = %v; want %v", seen, want)
	}
	if _, ok := a.Locate("bun:missing"); ok {
		t.Fatal("unknown node has a location")
	}
}

func TestDiscoverBunConfiguredRoots(t *testing.T) {
	for _, configured := range []string{"", "tests", "../outside"} {
		t.Run(configured, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "project")
			writeBunFiles(t, root, map[string]string{
				"bunfig.toml": "[test]\nroot = '" + configured + "'\n",
				"top.test.ts": "", "tests/inner.spec.cts": "",
			})
			writeBunFiles(t, base, map[string]string{"outside/external_test.js": ""})
			var got []string
			if err := New().Discover(context.Background(), root, func(e event.Event) { got = append(got, e.NodeID) }); err != nil {
				t.Fatal(err)
			}
			want := map[string][]string{
				"":           {"bun:tests/inner.spec.cts", "bun:top.test.ts"},
				"tests":      {"bun:tests/inner.spec.cts"},
				"../outside": {"bun:../outside/external_test.js"},
			}[configured]
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("configured root %q discovered %v; want %v", configured, got, want)
			}
		})
	}
}

func TestBunNonTableTestConfigurationFallsBack(t *testing.T) {
	for _, config := range []string{
		"test='not a table'\n",
		"test=false\n",
		"test=42\n",
		"test=- 1\n",
		"test=ignored\n",
		"test=[]\n",
		"test=['tests']\n",
		"[[test]]\nroot='missing'\n",
	} {
		t.Run(config, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"bunfig.toml":         config,
				"helper.ts":           `export {test} from "bun:test";`,
				"top.test.ts":         `import {test} from "./helper";`,
				"tests/inner.test.ts": `import {test} from "../helper";`,
			})
			a := New()
			if detection, ok := a.Detect(root); ok {
				t.Fatalf("ignored non-table test value detected Bun: %+v", detection)
			}
			writeBunFiles(t, root, map[string]string{"package.json": bunScriptPackage(t, "bun test")})
			if detection, ok := a.Detect(root); !ok || detection.RootDir != root {
				t.Fatalf("independent script evidence was ignored: %+v, %v", detection, ok)
			}
			var got []string
			if err := a.Discover(context.Background(), root, func(e event.Event) { got = append(got, e.NodeID) }); err != nil {
				t.Fatal(err)
			}
			want := []string{"bun:tests/inner.test.ts", "bun:top.test.ts"}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("ignored test config discovered %v; want default root %v", got, want)
			}
		})
	}
}

func TestBunNonStringConfigurationRootFallsBack(t *testing.T) {
	for _, rootValue := range []string{"42", "1e309", "+1e309", "-1e309", ".5e310", "-1.e309", "1.0e3_09", "true", "false", "[]", "['missing']", "{}", "{directory='missing'}", "''", "'tests'"} {
		t.Run(rootValue, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"bunfig.toml":         "[test]\nroot=" + rootValue + "\n",
				"helper.ts":           `export {test} from "bun:test";`,
				"top.test.ts":         `import {test} from "./helper";`,
				"tests/inner.test.ts": `import {test} from "../helper";`,
			})
			a := New()
			if detection, ok := a.Detect(root); !ok || detection.RootDir != root {
				t.Fatalf("test table was not detected: %+v, %v", detection, ok)
			}
			physicalRoot, err := canonicalPath(root)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			if err := a.Discover(context.Background(), root, func(e event.Event) {
				if e.Location == nil || e.Location.File != filepath.Join(physicalRoot, strings.TrimPrefix(e.NodeID, "bun:")) {
					t.Errorf("wrong discovered location: %+v", e)
				}
				got = append(got, e.NodeID)
			}); err != nil {
				t.Fatal(err)
			}
			want := []string{"bun:tests/inner.test.ts", "bun:top.test.ts"}
			if rootValue == "'tests'" {
				want = want[:1]
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("root %s discovered %v; want %v", rootValue, got, want)
			}
		})
	}
}

func TestBunCaseSensitiveConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		detected     bool
		want         []string
	}{
		{"uppercase table is ignored", "[TEST]\nroot = 'missing'\n", false, []string{"bun:tests/inner.test.ts", "bun:top.test.ts"}},
		{"uppercase key is ignored", "[test]\nRoot = 'missing'\n", true, []string{"bun:tests/inner.test.ts", "bun:top.test.ts"}},
		{"ignored key is not type checked", "[test]\nRoot = 42\n", true, []string{"bun:tests/inner.test.ts", "bun:top.test.ts"}},
		{"exact table wins", "[TEST]\nroot = 42\n[test]\nroot = 'tests'\n", true, []string{"bun:tests/inner.test.ts"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"bunfig.toml": tc.config, "top.test.ts": "", "tests/inner.test.ts": "",
			})
			detection, ok := New().Detect(root)
			if ok != tc.detected || ok && detection.RootDir != root {
				t.Fatalf("Detect = %+v, %v; want detected=%v at %s", detection, ok, tc.detected, root)
			}
			var got []string
			if err := New().Discover(context.Background(), root, func(e event.Event) { got = append(got, e.NodeID) }); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Discover = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestBunReopenedConfigurationTables(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		want         []string
	}{
		{"native test table", "[test]\nroot='.'\n[test]\ncoverage=false\n", []string{"bun:native.test.ts", "bun:tests/inner.test.ts"}},
		{"BOM before reopened table", "\xef\xbb\xbf[test]\nroot='tests'\n[test]\ncoverage=false\n", []string{"bun:tests/inner.test.ts"}},
		{"reenter after another table", "[test]\nroot='tests'\n[install]\noptional=false\n[test]\ncoverage=false\n", []string{"bun:tests/inner.test.ts"}},
		{"quoted equivalent headers", "[\"te\\u0073t\"]\nroot='tests'\n['test'] # reopened\ncoverage=false\n", []string{"bun:tests/inner.test.ts"}},
		{"dotted headers", "[test.options]\nfirst=true\n[test]\nroot='tests'\n[test.options]\nsecond=false\n", []string{"bun:tests/inner.test.ts"}},
		{"inline table", "test={root='tests'}\n[test]\ncoverage=false\n", []string{"bun:tests/inner.test.ts"}},
		{"inline table before later header", "[test]\nroot='tests'\n[test]\noptions={first=true}\n[test.options]\nsecond=false\n", []string{"bun:tests/inner.test.ts"}},
		{"dotted extension of inline table", "[test]\nroot='tests'\noptions={first=true}\n[test]\noptions.second=false\n", []string{"bun:tests/inner.test.ts"}},
		{"multiline strings and arrays", "note=\"\"\"\n[test]\nroot='missing'\n\"\"\"\nlabels=[\n'[test]', # not a header\n'root=missing',\n]\n[test]\nroot='tests'\n[test]\ncoverage=false\n", []string{"bun:tests/inner.test.ts"}},
		{"reserved-looking key", "\"\\u005f_tt_bun_reopened_0\"='untouched'\n[test]\nroot='tests'\n[test]\ncoverage=false\n", []string{"bun:tests/inner.test.ts"}},
		{"array child context", "[[group]]\n[group.child]\nfirst=1\n[group.child]\nsecond=2\n[[group]]\n[group.child]\nsecond=3\n[test]\nroot='tests'\n", []string{"bun:tests/inner.test.ts"}},
		{"indented headers", "  [test]\nroot='tests'\n\t[test] # again\ncoverage=false\n", []string{"bun:tests/inner.test.ts"}},
		{"multiline literal and escaped quotes", "note='''\n[test]\nroot='missing'\n'''\nquoted=\"\\\"[test]\\\"\"\n[test]\nroot='tests'\n[test]\ncoverage=false\n", []string{"bun:tests/inner.test.ts"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"bunfig.toml":         tc.config,
				"helper.ts":           `export {test} from "bun:test";`,
				"native.test.ts":      `import {test} from "./helper";test("native",()=>{});`,
				"tests/inner.test.ts": `import {test} from "../helper";test("inner",()=>{});`,
			})
			a := New()
			if detection, ok := a.Detect(root); !ok || detection.RootDir != root {
				t.Fatalf("valid reopened config was not detected: %+v, %v", detection, ok)
			}
			var got []string
			if err := a.Discover(context.Background(), root, func(e event.Event) { got = append(got, e.NodeID) }); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("reopened config discovered %v; want %v", got, tc.want)
			}
		})
	}
}

func TestBunConfigurationSyntaxSeparators(t *testing.T) {
	for _, tc := range []struct{ name, separator string }{
		{"CR", "\r"},
		{"line separator", "\u2028"},
		{"paragraph separator", "\u2029"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"bunfig.toml":          "[test]" + tc.separator + "root=\"cases\"" + tc.separator,
				"helper.ts":            `export {test} from "bun:test";`,
				"outside.test.ts":      `import {test} from "./helper";test("outside",()=>{});`,
				"cases/native.test.ts": `import {test} from "../helper";test("inside",()=>{});`,
			})
			a := New()
			if detection, ok := a.Detect(root); !ok || detection.RootDir != root {
				t.Fatalf("native separator was not detected: %+v, %v", detection, ok)
			}
			var got []string
			if err := a.Discover(context.Background(), root, func(e event.Event) { got = append(got, e.NodeID) }); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, []string{"bun:cases/native.test.ts"}) {
				t.Fatalf("native separator discovered %v", got)
			}
		})
	}
}

func TestBunConfigurationPreservesQuotedSeparators(t *testing.T) {
	root := t.TempDir()
	quotedRoot := "cases\u2028and\u2029more"
	config := "# comment ends here\u2028note=\"\"\"literal\u2028text\u2029[test]\"\"\"\r\n[test]\rroot='" + quotedRoot + "'\u2029[test]\u2028coverage=false\r"
	document, err := decodeBunConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	if document["note"] != "literal\u2028text\u2029[test]" {
		t.Fatalf("multiline quoted text changed: %q", document["note"])
	}
	writeBunFiles(t, root, map[string]string{
		"bunfig.toml":                  config,
		quotedRoot + "/native.test.ts": "",
		"outside.test.ts":              "",
	})
	var got []string
	if err := New().Discover(context.Background(), root, func(e event.Event) { got = append(got, e.NodeID) }); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"bun:" + quotedRoot + "/native.test.ts"}) {
		t.Fatalf("quoted separators changed the configured root: %v", got)
	}
}

func TestBunNativeConfigurationKeys(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		fields       map[string]any
	}{
		{"define key", "[define]\n$DEBUG='true'\n", map[string]any{"define": map[string]any{"$DEBUG": "true"}}},
		{"dotted keys", "$meta.@entry:flag='native'\n", map[string]any{"$meta": map[string]any{"@entry:flag": "native"}}},
		{"table keys", "[$meta.@entry:flag]\n$DEBUG=true\n", map[string]any{"$meta": map[string]any{"@entry:flag": map[string]any{"$DEBUG": true}}}},
		{"inline keys", "metadata={$DEBUG=true,@entry:flag='native'}\n", map[string]any{"metadata": map[string]any{"$DEBUG": true, "@entry:flag": "native"}}},
		{"array table key", "[[$items]]\n$DEBUG=true\n", map[string]any{"$items": []map[string]any{{"$DEBUG": true}}}},
		{"adjacent keys", "metadata='native'$DEBUG=true @entry:flag=false\n", map[string]any{"metadata": "native", "$DEBUG": true, "@entry:flag": false}},
		{"numeric dotted key", "metadata . 1.2='native'\n", map[string]any{"metadata": map[string]any{"1.2": "native"}}},
		{"numeric key spelling", "01='octal'\n1e+2='exponent'\n.5='fraction'\n", map[string]any{"01": "octal", "1e+2": "exponent", ".5": "fraction"}},
		{"numeric table key", "[metadata . 1.2]\n$DEBUG=true\n", map[string]any{"metadata": map[string]any{"1.2": map[string]any{"$DEBUG": true}}}},
		{"numeric inline key", "metadata={1.2='native'}\n", map[string]any{"metadata": map[string]any{"1.2": "native"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := tc.config + "[test]\nroot='tests'\n"
			document, err := decodeBunConfig(config)
			if err != nil {
				t.Fatal(err)
			}
			tc.fields["test"] = map[string]any{"root": "tests"}
			if !reflect.DeepEqual(document, tc.fields) {
				t.Fatalf("native key identity changed: %#v; want %#v", document, tc.fields)
			}
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"bunfig.toml":         config,
				"top.test.ts":         "",
				"tests/inner.test.ts": "",
			})
			a := New()
			if detection, ok := a.Detect(root); !ok || detection.RootDir != root {
				t.Fatalf("native keys prevented detection: %+v, %v", detection, ok)
			}
			var got []string
			if err := a.Discover(context.Background(), root, func(e event.Event) { got = append(got, e.NodeID) }); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, []string{"bun:tests/inner.test.ts"}) {
				t.Fatalf("native keys changed discovery: %v", got)
			}
		})
	}
}

func TestBunConfigurationMultilineCarriageReturns(t *testing.T) {
	for _, tc := range []struct{ name, value, want string }{
		{"basic standalone CR", "\"\"\"a\rb\"\"\"", "a\rb"},
		{"basic CRLF", "\"\"\"a\r\nb\"\"\"", "a\r\nb"},
		{"literal standalone CR", "'''a\rb'''", "a\rb"},
		{"literal CRLF", "'''a\r\nb'''", "a\r\nb"},
		{"literal escapes and quotes", "'''a\\n\"b\rc'''", "a\\n\"b\rc"},
		{"basic initial CR", "\"\"\"\ra\rb\"\"\"", "\ra\rb"},
		{"basic initial CRLF", "\"\"\"\r\na\r\nb\"\"\"", "\r\na\r\nb"},
		{"literal initial CR", "'''\ra\rb'''", "\ra\rb"},
		{"literal initial CRLF", "'''\r\na\r\nb'''", "\r\na\r\nb"},
		{"basic slow path folds CR", "\"\"\"a\rb\\n\"\"\"", "a\nb\n"},
		{"basic slow path folds CRLF", "\"\"\"a\r\nb\\n\"\"\"", "a\nb\n"},
		{"basic initial slow path CRLF", "\"\"\"\r\na\\n\"\"\"", "\na\n"},
		{"basic slow path before CR", "\"\"\"a\\n\rb\"\"\"", "a\n\nb"},
		{"literal slash does not fold CRLF", "'''a\\n\r\nb'''", "a\\n\r\nb"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			document, err := decodeBunConfig("[test]\nroot='tests'\nunused=" + tc.value + "\n")
			if err != nil {
				t.Fatal(err)
			}
			if got := document["test"].(map[string]any)["unused"]; got != tc.want {
				t.Fatalf("native multiline value = %q; want %q", got, tc.want)
			}
		})
	}
}

func TestBunConfigurationOverflowFloatValues(t *testing.T) {
	for _, token := range []string{"1e309", "+1e309", "-1e309", ".5e310", "-.5e310", "1.e309", "+ 1.0E+309", "1.0e3_09", "1_0.0e309", strings.Repeat("9", 310) + ".0"} {
		t.Run(token, func(t *testing.T) {
			document, err := decodeBunConfig("values=[" + token + ",{overflow=" + token + "}]\n[test]\nroot=" + token + "\n")
			if err != nil {
				t.Fatal(err)
			}
			values := document["values"].([]any)
			sign := 1
			if token[0] == '-' {
				sign = -1
			}
			for _, value := range []any{values[0], values[1].(map[string]any)["overflow"], document["test"].(map[string]any)["root"]} {
				if floating, ok := value.(float64); !ok || !math.IsInf(floating, sign) {
					t.Fatalf("overflow %s = %#v; want signed infinity %d", token, value, sign)
				}
			}
		})
	}
}

func TestBunNativeConfigurationValues(t *testing.T) {
	for _, tc := range []struct{ name, config, directory string }{
		{"bare root", "[test]\nroot=tests\n", "tests"},
		{"bare identifier punctuation", "[test]\nroot=test_cases-extra\n", "test_cases-extra"},
		{"at-sign bare root", "[test]\nroot=@tests\n", "@tests"},
		{"quoted colon assignment", "[test]\n\"root\": \"tests\"\n", "tests"},
		{"literal quoted colon assignment", "[test]\n'root' \t: tests\n", "tests"},
		{"quoted dotted colon assignment", "\"test\".\"root\": \"tests\"\n", "tests"},
		{"bare dotted quoted colon assignment", "test.\"root\": tests\n", "tests"},
		{"quoted inline colon assignment", "\"test\": {\"root\": tests}\n", "tests"},
		{"nested inline colon assignment", "metadata={\"labels\": [\"left:right\", {\"name\": first}]}\n[test]\n\"root\": tests\n", "tests"},
		{"colon remains in quoted key and value", "\"ignored:key\"='left:right'\n[test]\n\"root\": 'tests:cases'\n", "tests:cases"},
		{"colon remains in bare value", "[test]\n\"root\": tests:cases\n", "tests:cases"},
		{"bare inline table", "test={root=tests}\n", "tests"},
		{"bare dotted value", "test.root=tests\n", "tests"},
		{"bare array and nested inline values", "labels=[first,{name=second}]\n[test]\nroot=tests\n", "tests"},
		{"bare reopened value", "[test]\ncoverage=false\n[test]\nroot=tests\n", "tests"},
		{"same-line quoted root", "[test]\nroot='tests' coverage=false\n", "tests"},
		{"adjacent quoted root", "[test]\nroot='tests'coverage=false\n", "tests"},
		{"adjacent quoted colon keys", "[test]\n\"root\":\"tests\"\"coverage\":false\n", "tests"},
		{"adjacent dotted key", "note='unchanged'test . 'root'='tests'\n", "tests"},
		{"adjacent array", "[test]\nlabels=['root=wrong',{note='coverage=false'}]root='tests'\n", "tests"},
		{"adjacent inline table", "metadata={note='root=wrong'}test={root='tests'}\n", "tests"},
		{"adjacent multiline string", "[test]\nnote=\"\"\"root='wrong'\ncoverage=true\"\"\"root='tests'\n", "tests"},
		{"adjacent quoted root with literal assignment", "[test]\nroot='tests coverage=false'coverage=false\n", "tests coverage=false"},
		{"same-line bare root", "[test]\nroot=tests coverage=false\n", "tests"},
		{"same-line numeric value", "[test]\ntimeout=100 root='tests'\n", "tests"},
		{"same-line boolean value", "[test]\ncoverage=false root='tests'\n", "tests"},
		{"same-line quoted key", "[test]\ncoverage=false 'root'='tests'\n", "tests"},
		{"same-line quoted colon key", "[test]\ncoverage=false \"root\": tests\n", "tests"},
		{"same-line dotted key", "metadata.enabled=false test . 'root'='tests'\n", "tests"},
		{"same-line inline table", "metadata={labels=['root=wrong', {name=first}]} test={root='tests'}\n", "tests"},
		{"same-line multiline array", "[test]\nlabels=[\n'root=wrong', # coverage=false\n{note='root=wrong coverage=true'},\n] root='tests' # root='wrong'\n", "tests"},
		{"same-line quoted assignment text", "note=\"root='wrong' coverage=true\" test.root='tests'\n", "tests"},
		{"same-line quoted root with spaces", "[test]\nroot='tests coverage=false' coverage=false\n", "tests coverage=false"},
		{"same-line multiline string", "[test]\nnote=\"\"\"root='wrong'\ncoverage=true\"\"\" root='tests'\n", "tests"},
		{"same-line reopened tables", "[test]\nroot='tests' timeout=100\n[test]\ncoverage=false note='root=wrong'\n", "tests"},
		{"bare BOM and syntax separators", "\xef\xbb\xbf[test]\rroot=tests\u2028[test]\u2029coverage=false\r", "tests"},
		{"bare nan is a string", "[test]\nroot=nan\n", "nan"},
		{"bare inf is a string", "[test]\nroot=inf\n", "inf"},
		{"leading decimal point", "[test]\nroot=tests\ncoverageThreshold=.5\n", "tests"},
		{"trailing decimal point", "[test]\nroot=tests\ncoverageThreshold=1.\n", "tests"},
		{"numeric inline and reopened tables", "test={root=tests,coverageThreshold=.5}\n[test]\ntimeout=1.\n", "tests"},
		{"native legacy octal timeout", "[test]\nroot=tests\ntimeout=010\n", "tests"},
		{"native uppercase radix timeout", "[test]\nroot=tests\ntimeout=0X10\n", "tests"},
		{"wide decimal metadata", "unused=9223372036854775808\n[test]\nroot='tests'\n", "tests"},
		{"wide negative decimal metadata", "unused=-9223372036854775809\n[test]\nroot='tests'\n", "tests"},
		{"CR in basic metadata", "[test]\nroot='tests'\nunused=\"\"\"a\rb\"\"\"\n", "tests"},
		{"CRLF in literal metadata", "[test]\nroot='tests'\nunused='''a\r\nb'''\n", "tests"},
		{"spaced positive metadata", "unused=+ 1\n[test]\nroot='tests'\n", "tests"},
		{"spaced negative metadata", "unused=- \t1\n[test]\nroot='tests'\n", "tests"},
		{"semicolon project comment", "; project config\n[test]\nroot='tests'\n", "tests"},
		{"indented semicolon comment", " \t; project [not a table]\n[test]\nroot='tests'\n ; root='wrong'\n", "tests"},
		{"semicolon after Unicode newline", "; project\u2028[test]\u2029; root='wrong'\u2028root='tests'\n", "tests"},
		{"semicolon stays inside strings", "[test]\nroot='tests;cases'\n", "tests;cases"},
		{"identity escape", "[test]\nroot=\"tests\\q\"\n", "testsq"},
		{"multiline identity escape", "[test]\nroot=\"\"\"tests\\q\"\"\"\n", "testsq"},
		{"native tab escape is form feed", "[test]\nroot=\"tests\\tmore\"\n", "tests\fmore"},
		{"native form feed escape is tab", "[test]\nroot=\"tests\\fmore\"\n", "tests\tmore"},
		{"native vertical tab escape", "[test]\nroot=\"tests\\vmore\"\n", "tests\vmore"},
		{"identity Unicode escape", "[test]\nroot=\"tests\\λ\"\n", "testsλ"},
		{"uppercase U is an identity escape", "[test]\nroot=\"tests\\U00000041\"\n", "testsU00000041"},
		{"fixed Unicode escape", "[test]\nroot=\"tests\\u0041\"\n", "testsA"},
		{"octal escape", "[test]\nroot=\"tests\\040more\"\n", "tests more"},
		{"octal escape leaves fourth digit", "[test]\nroot=\"tests\\0407more\"\n", "tests 7more"},
		{"octal escape stops below 256", "[test]\nroot=\"tests\\400more\"\n", "tests 0more"},
		{"eight and nine identity escapes", "[test]\nroot=\"tests\\8\\9\"\n", "tests89"},
		{"literal escape stays literal", "[test]\nroot='tests\\tmore'\n", "tests\\tmore"},
		{"escaped identity slash stays literal", "[test]\nroot=\"tests\\\\q\"\n", "tests\\q"},
		{"Unicode tab is not the native tab escape", "[test]\nroot=\"tests\\u0009more\"\n", "tests\tmore"},
		{"escaped slash", "[test]\nroot=\"tests\\/cases\"\n", "tests/cases"},
		{"braced Unicode escape", "[test]\nroot=\"tests\\u{20}cases\"\n", "tests cases"},
		{"multiline braced Unicode escape", "[test]\nroot=\"\"\"tests\\u{20}cases\"\"\"\n", "tests cases"},
		{"zero padded braced Unicode escape", "[test]\nroot=\"tests\\u{0000020}cases\"\n", "tests cases"},
		{"long zero padded braced Unicode escape", "[test]\nroot=\"tests\\u{000000000000000000000020}cases\"\n", "tests cases"},
		{"initial multiline basic newline", "[test]\nroot=\"\"\"\ntests\"\"\"\n", "\ntests"},
		{"initial multiline literal newline", "[test]\nroot='''\ntests'''\n", "\ntests"},
		{"initial literal newline keeps escapes and quotes", "[test]\nroot='''\ntests\\u{20}\"cases'''\n", "\ntests\\u{20}\"cases"},
		{"initial literal newline keeps trailing quote", "[test]\nroot='''\ntests''''\n", "\ntests'"},
		{"hex escape", "[test]\nroot=\"tests\\x20cases\"\n", "tests cases"},
		{"continuation keeps space", "[test]\nroot=\"\"\"tests\\\n cases\"\"\"\n", "tests cases"},
		{"continuation keeps tabs", "[test]\nroot=\"\"\"tests\\\n\t cases\"\"\"\n", "tests\t cases"},
		{"continuation keeps blank line", "[test]\nroot=\"\"\"tests\\\n\n cases\"\"\"\n", "tests\n cases"},
		{"CRLF continuation", "[test]\nroot=\"\"\"tests\\\r\n cases\"\"\"\n", "tests cases"},
		{"Unicode continuation", "[test]\nroot=\"\"\"tests\\\u2028 cases\"\"\"\n", "tests cases"},
		{"space before continuation newline", "[test]\nroot=\"\"\"tests\\ \n cases\"\"\"\n", "tests \n cases"},
		{"leading continuation", "[test]\nroot=\"\"\"\\\n cases\"\"\"\n", " cases"},
		{"leading continuation keeps blank line", "[test]\nroot=\"\"\"\\\n\n cases\"\"\"\n", "\n cases"},
		{"leading repeated continuations", "[test]\nroot=\"\"\"\\\n\\\n\n cases\"\"\"\n", "\n cases"},
		{"literal string stays literal", "[test]\nroot='''tests\\\n cases'''\n", "tests\\\n cases"},
		{"ordinary string escape stays intact", "[test]\nroot=\"tests\\n cases\"\n", "tests\n cases"},
		{"escaped backslash stays intact", "[test]\nroot=\"\"\"tests\\\\ cases\"\"\"\n", "tests\\ cases"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"bunfig.toml":                    tc.config,
				"helper.ts":                      `export {test} from "bun:test";`,
				"outside.test.ts":                `import {test} from "./helper";`,
				"testscases/wrong.test.ts":       `import {test} from "../helper";`,
				tc.directory + "/native.test.ts": `import {test} from "../helper";`,
			})
			a := New()
			if detection, ok := a.Detect(root); !ok || detection.RootDir != root {
				t.Fatalf("native config was not detected: %+v, %v", detection, ok)
			}
			var got []event.Event
			if err := a.Discover(context.Background(), root, func(e event.Event) { got = append(got, e) }); err != nil {
				t.Fatal(err)
			}
			wantFile, err := canonicalPath(filepath.Join(root, tc.directory, "native.test.ts"))
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0].Location == nil || got[0].Location.File != wantFile {
				t.Fatalf("native config discovered %+v; want only %q", got, wantFile)
			}
		})
	}
}

func TestBunWideConfigurationIntegerValues(t *testing.T) {
	document, err := decodeBunConfig("positive=9223372036854775808\nrounded=9223372036854775809\nnegative=-9223372036854775809\nseparated=9_223_372_036_854_775_808\n[test]\nroot='tests'\n")
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]float64{
		"positive":  9223372036854775808,
		"rounded":   9223372036854775808,
		"negative":  -9223372036854775808,
		"separated": 9223372036854775808,
	} {
		if got, ok := document[key].(float64); !ok || got != want {
			t.Fatalf("%s = %#v; want native f64 %g", key, document[key], want)
		}
	}
}

func TestBunNativeConfigurationScalars(t *testing.T) {
	document, err := decodeBunConfig("leading=.5 # .9 is a comment\ntrailing=1.\nvalues=[-.5,+1.,1.e2,{threshold=.25}]\nwords=[inf,nan]\nliteral='.5 \\/ \\u{20}'\nquoted=\".5 inf nan \\\\/ \\\\u{20}\"\n[test]\nroot=tests\n[test]\ncoverageThreshold=.5\n")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"leading":  float64(.5),
		"trailing": float64(1),
		"values":   []any{float64(-.5), float64(1), float64(100), map[string]any{"threshold": float64(.25)}},
		"words":    []any{"inf", "nan"},
		"literal":  `.5 \/ \u{20}`,
		"quoted":   `.5 inf nan \/ \u{20}`,
		"test":     map[string]any{"root": "tests", "coverageThreshold": float64(.5)},
	}
	if !reflect.DeepEqual(document, want) {
		t.Fatalf("native scalar values changed: %#v; want %#v", document, want)
	}
	for _, tc := range []struct {
		token string
		want  int64
	}{
		{"010", 8}, {"0X10", 16}, {"-0x10", -16}, {"+0B10", 2},
		{"08", 8}, {"078", 78},
	} {
		document, err := decodeBunConfig("[test]\ntimeout=" + tc.token + "\n[test]\nroot=tests\n")
		if err != nil {
			t.Fatalf("native integer %s: %v", tc.token, err)
		}
		if got := document["test"].(map[string]any)["timeout"]; got != tc.want {
			t.Fatalf("native integer %s = %#v; want %d", tc.token, got, tc.want)
		}
	}
}

func TestBunConfigurationTokenBoundaries(t *testing.T) {
	document, err := decodeBunConfig("negative=- 1\npositive=+ \t1\nfraction=- .5\nvalues=[- 2,+ \t3,{value=- 4}]\nquoted=\"- 1 root='other'\"\nliteral='+ 1 \"root\":\"other\"'\n# root='wrong'coverage=true\nmetadata={note='root=wrong'}test.root='tests' # root='wrong'coverage=true\n")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"negative": int64(-1),
		"positive": int64(1),
		"fraction": float64(-.5),
		"values":   []any{int64(-2), int64(3), map[string]any{"value": int64(-4)}},
		"quoted":   "- 1 root='other'",
		"literal":  `+ 1 "root":"other"`,
		"metadata": map[string]any{"note": "root=wrong"},
		"test":     map[string]any{"root": "tests"},
	}
	if !reflect.DeepEqual(document, want) {
		t.Fatalf("token normalization changed values or assignment boundaries: %#v; want %#v", document, want)
	}
}

func TestBunLargeReopenedConfiguration(t *testing.T) {
	var source strings.Builder
	source.WriteString("[test]\nroot=tests\n")
	for i := range 2048 {
		source.WriteString("[test]\nunused_" + strconv.Itoa(i) + "=native_value\n")
	}
	document, err := decodeBunConfig(source.String())
	if err != nil {
		t.Fatal(err)
	}
	fields := document["test"].(map[string]any)
	for i := range 2048 {
		if fields["unused_"+strconv.Itoa(i)] != "native_value" {
			t.Fatalf("reopened section %d was lost", i)
		}
	}
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{
		"bunfig.toml":         source.String(),
		"top.test.ts":         "",
		"tests/inner.test.ts": "",
	})
	a := New()
	if detection, ok := a.Detect(root); !ok || detection.RootDir != root {
		t.Fatalf("large reopened configuration was not detected: %+v, %v", detection, ok)
	}
	var got []string
	if err := a.Discover(context.Background(), root, func(e event.Event) { got = append(got, e.NodeID) }); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"bun:tests/inner.test.ts"}) {
		t.Fatalf("large configuration ignored test.root: %v", got)
	}
	if _, err := decodeBunConfig(source.String() + "[test]\nunused_0=false\n"); err == nil {
		t.Fatal("large configuration lost duplicate-key validation")
	}
}

func TestBunReopenedConfigurationArrayOrder(t *testing.T) {
	document, err := decodeBunConfig("[[group]]\n[group.child]\nfirst=1\n[group.child]\nsecond=2\n[[group.entries]]\nvalue='first'\n[[group.entries]]\nvalue='second'\n[[group]]\n[group.child]\nsecond=3\n[group.child]\nthird=4\n[test]\nroot='tests'\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{
		{"child": map[string]any{"first": int64(1), "second": int64(2)}, "entries": []map[string]any{{"value": "first"}, {"value": "second"}}},
		{"child": map[string]any{"second": int64(3), "third": int64(4)}},
	}
	if !reflect.DeepEqual(document["group"], want) {
		t.Fatalf("array elements or declaration order changed: %#v", document["group"])
	}
}

func TestBunReopenedConfigurationRetainsErrors(t *testing.T) {
	for _, config := range []string{
		"[test]\nroot='.'\n[test]\nroot='tests'\n",
		"[test]\nroot='.'\n[test]\ncoverage=\n",
		"[test]\nroot='.'\n[test]\nroot=42\n",
		"[test]\nroot='.'\n[test]\noptions.first=true\n[test.options]\nfirst=false\n",
		"[test]\nroot='.'\n[test]\noptions=true\n[test.options]\nfirst=false\n",
		"[test]\nroot='.'\noptions={first=true}\n[test]\noptions={second=false}\n",
		"[test]\nroot='.'\n[test]\noptions={first=true}\n[test]\noptions={second=false}\n",
		"[test.options]\nfirst=true\n[test]\nroot='.'\n[test]\noptions={second=false}\n",
		"test=false\n[test]\nroot='.'\n",
		"[[group]]\nfirst=1\n[group]\nsecond=2\n[test]\nroot='.'\n",
		"[[group]]\n[group.child]\nvalue=1\n[group.child]\nvalue=2\n[[group]]\n[group.child]\nother=3\n[test]\nroot='.'\n",
		"[test]\nroot=tests\nroot=other\n",
		"[test]\nroot=tests\n[test]\nroot=other\n",
		"[test]\nroot=tests\n[test]\ncoverage=\n",
		"[test]\nroot=tests cases\n",
		"[test]\nroot=123abc\n",
		"[test]\nroot=0xZZ\n",
		"[test]\nroot=tests\ncoverageThreshold=.\n",
		"[test]\nroot=tests\ncoverageThreshold=1.e\n",
		"[test]\nroot=tests\ncoverageThreshold=1._0\n",
		"[test]\nroot=tests\ncoverageThreshold=.5oops\n",
		"[test]\nroot=\"tests\\u{}cases\"\n",
		"[test]\nroot=\"tests\\u{110000}cases\"\n",
		"[test]\nroot=\"tests\\u{D800}cases\"\n",
		"[test]\nroot=\"tests\\u{ZZ}cases\"\n",
		"[test]\nroot=\"tests\\u{000000000000110000}cases\"\n",
		"[test]\nroot=\"tests\\u{0000020Q}cases\"\n",
		"[test]\nroot=tests\ntimeout=0X\n",
		"[test]\nroot=tests\ntimeout=0X_FF\n",
		"[test]\nroot=tests\ntimeout=01_0\n",
		"[test]\nroot=tests\ntimeout=078.1\n",
		"[test]\nroot=tests\ntimeout=078e2\n",
		"[test]\nroot='tests'; inline comments are not native\n",
		"[test]; header comment is not native\nroot='tests'\n",
		"[test]\nroot=tests\nunused=9223372036854775808_\n",
		"[test]\nroot=tests\nunused=9223372036854775808oops\n",
		"[test]\nroot=tests\nunused=9223372036854775808__0\n",
		"[test]\nroot=\"tests\\x2Qmore\"\n",
		"[test]\nroot=\"\"\"tests\\x20more\"\"\"\n",
		"[test]\nroot=\"tests\\18more\"\n",
		"[test]\nroot=\"tests\\128more\"\n",
		"[test]\nroot=\"tests\\1\"\n",
		"[test]\nroot=\"tests\\12\"\n",
		"test={root=tests coverage=false}\n",
		"test={root='tests' coverage=false}\n",
		"test={root='tests'\ncoverage=false}\n",
		"[test]\nroot='tests' root='other'\n",
		"[test]\nroot='tests' coverage=false coverage=true\n",
		"[test]\nroot='tests' options=true options.first=false\n",
		"[test]\nroot='tests' timeout=123abc\n",
		"[test]\nroot=123abc coverage=false\n",
		"[test]\nroot=tests cases coverage=false\n",
		"[test]\nroot='tests' options={first=true second=false}\n",
		"test={root=tests,root=other}\n",
		"[test]\nroot=tests\nbad key=value\n",
		"[test]\nroot=@ tests\n",
		"[test]\nroot=tests@cases\n",
		"[test]\nroot=@@tests\n",
		"[test]\nroot: \"tests\"\n",
		"[test]\n\"root\":: \"tests\"\n",
		"[test]\n\"root\" => \"tests\"\n",
		"[test]\n\"root\":= \"tests\"\n",
		"[test]:\n\"root\": \"tests\"\n",
		"[\"test\":]\nroot='tests'\n",
		"test.\"root\" bare: \"tests\"\n",
		"unused=\"left\":\"right\"\n[test]\nroot='tests'\n",
		"[test]\n\"root\": tests: cases\n",
		"[test] root='tests'\n",
		"[test]root='tests'\n",
		"[test]\nroot='tests'root='other'\n",
		"[test]\n\"root\":\"tests\"\"root\":\"other\"\n",
		"[test]\nroot='tests'options=true options.first=false\n",
		"[test]\nroot='tests'coverage=123abc\n",
		"[test]\nroot='tests'coverage=+ 123abc\n",
		"[test]\nroot='tests'coverage=- .5oops\n",
		"[test]\nroot='tests'coverage=+ +1\n",
		"[test]\nroot='tests'coverage=- -1\n",
		"[test]\nroot='tests'coverage=+ nope\n",
		"[test]\nroot='tests'coverage=-\n",
		"test={root='tests'coverage=false}\n",
		"[test]\nlabels=['first'root='wrong']root='tests'\n",
		"$bad@key=true\n[test]\nroot='tests'\n",
		"@@bad=true\n[test]\nroot='tests'\n",
		"@ bad=true\n[test]\nroot='tests'\n",
		"$DEBUG: true\n[test]\nroot='tests'\n",
		"$DEBUG=true\n'$DEBUG'=false\n[test]\nroot='tests'\n",
		"[$bad@key]\nvalue=true\n[test]\nroot='tests'\n",
		"metadata={$bad@key=true}\n[test]\nroot='tests'\n",
		"123abc=true\n[test]\nroot='tests'\n",
		"metadata.1__2=true\n[test]\nroot='tests'\n",
		"[test]\nroot='tests'\nunused=\"a\rb\"\n",
		"[test]\nroot='tests'\nunused='a\rb'\n",
		"[test]\nroot='tests'\nunused=\"\"\"a\rb\n",
		"[test]\nroot='tests'\nunused='''a\rb\n",
		"[test]\nroot=1e309oops\n",
		"[test]\nroot=1e3__09\n",
		"[test]\nroot=1e309_\n",
		"[test]\nroot=1.e+309_\n",
		"[test]\nroot=.5_e309\n",
		"[test]\nroot=00.5e309\n",
	} {
		t.Run(config, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"bunfig.toml":    config,
				"package.json":   bunScriptPackage(t, "bun test"),
				"native.test.ts": "",
			})
			var got []event.Event
			if err := New().Discover(context.Background(), root, func(e event.Event) { got = append(got, e) }); err == nil || !strings.Contains(err.Error(), "read Bun test configuration") {
				t.Fatalf("invalid reopened config did not surface its error: %v", err)
			}
			if len(got) != 0 {
				t.Fatalf("invalid config emitted runnable nodes: %+v", got)
			}
		})
	}
}

func TestDiscoverBunErrorsAndEmpty(t *testing.T) {
	for _, contents := range []string{"[test", "test='unterminated\n", "test=false\n[test]\nroot='tests'\n"} {
		t.Run(contents, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"bunfig.toml":  contents,
				"package.json": bunScriptPackage(t, "bun test"),
			})
			if _, ok := New().Detect(root); !ok {
				t.Fatal("independent script evidence should still detect malformed config")
			}
			if err := New().Discover(context.Background(), root, func(event.Event) { t.Error("invalid configuration emitted a node") }); err == nil {
				t.Fatal("invalid bunfig was ignored")
			}
		})
	}
	root := t.TempDir()
	if err := New().Discover(context.Background(), root, func(event.Event) { t.Error("empty project emitted a node") }); err != nil {
		t.Fatal(err)
	}
	writeBunFiles(t, root, map[string]string{"bunfig.toml": "[test]\nroot = 'missing'\n"})
	if err := New().Discover(context.Background(), root, func(event.Event) {}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing configured root error = %v", err)
	}
}

func TestDiscoverBunDanglingConfiguredRoot(t *testing.T) {
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{"bunfig.toml": "[test]\nroot = 'missing-link'\n"})
	if err := os.Symlink(filepath.Join(root, "not-created"), filepath.Join(root, "missing-link")); err != nil {
		t.Fatal(err)
	}
	err := New().Discover(context.Background(), root, func(event.Event) {
		t.Error("invalid configured root emitted a node")
	})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dangling configured root error = %v", err)
	}
}

func TestDiscoverBunCancellation(t *testing.T) {
	root := t.TempDir()
	writeBunFiles(t, root, map[string]string{"a.test.ts": "", "b.test.ts": ""})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := New().Discover(ctx, root, func(event.Event) { t.Error("canceled discovery emitted a node") }); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Discover = %v", err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	var names []string
	err := New().Discover(ctx, root, func(e event.Event) {
		names = append(names, e.Name)
		cancel()
	})
	if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(names, []string{"a.test.ts"}) {
		t.Fatalf("mid-walk cancellation = %v, files %v", err, names)
	}
}

func TestBunFileIdentityPathsAndURLs(t *testing.T) {
	root := t.TempDir()
	name := "name::with space.test.ts"
	writeBunFiles(t, root, map[string]string{name: ""})
	canonical, err := canonicalPath(root)
	if err != nil {
		t.Fatal(err)
	}
	wantAbs := filepath.Join(canonical, name)
	fileURL := (&url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(root, name))}).String()
	for _, path := range []string{name, filepath.Join(root, name), fileURL} {
		id, abs, err := fileIdentity(root, path)
		if err != nil || id != "bun:name%3A%3Awith space.test.ts" || abs != wantAbs {
			t.Fatalf("fileIdentity(%q) = %q, %q, %v", path, id, abs, err)
		}
	}
	id, _, err := fileIdentity(root, "../outside.test.ts")
	if err != nil || id != "bun:../outside.test.ts" {
		t.Fatalf("external identity = %q, %v", id, err)
	}
	for _, invalid := range []string{"file:///bad%zz", "file://remote/tmp/test.ts", "file:"} {
		if _, _, err := fileIdentity(root, invalid); err == nil {
			t.Errorf("invalid file URL %q accepted", invalid)
		}
	}
}

func TestBunSymlinkRootIdentity(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "real")
	writeBunFiles(t, root, map[string]string{
		"package.json": bunScriptPackage(t, "bun test"), "math.test.ts": "",
	})
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	if detected, ok := New().Detect(alias); !ok || detected.RootDir != alias {
		t.Fatalf("Detection must retain supplied absolute root: %+v, %v", detected, ok)
	}
	var got []event.Event
	if err := New().Discover(context.Background(), alias, func(e event.Event) { got = append(got, e) }); err != nil {
		t.Fatal(err)
	}
	id, file, err := fileIdentity(root, filepath.Join(root, "math.test.ts"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].NodeID != id || got[0].Location.File != file {
		t.Fatalf("symlink discovery = %+v; want %s at %s", got, id, file)
	}
	aliasID, aliasFile, err := fileIdentity(alias, filepath.Join(root, "math.test.ts"))
	if err != nil || aliasID != id || aliasFile != file {
		t.Fatalf("real runtime path under alias root = %q, %q, %v", aliasID, aliasFile, err)
	}
}

func TestBunSymlinkConfiguredSiblingRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "physical", "project")
	writeBunFiles(t, root, map[string]string{"bunfig.toml": "[test]\nroot = '../tests'\n"})
	target := filepath.Join(base, "physical", "tests", "sibling.test.ts")
	writeBunFiles(t, filepath.Dir(target), map[string]string{filepath.Base(target): ""})
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	a := New()
	if detected, ok := a.Detect(alias); !ok || detected.RootDir != alias {
		t.Fatalf("configured symlink detection = %+v, %v", detected, ok)
	}
	var got []event.Event
	if err := a.Discover(context.Background(), alias, func(e event.Event) { got = append(got, e) }); err != nil {
		t.Fatal(err)
	}
	physical, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	id := "bun:../tests/sibling.test.ts"
	if len(got) != 1 || got[0].NodeID != id || got[0].Location == nil || got[0].Location.File != physical {
		t.Fatalf("configured sibling discovery = %+v; want %s at %s", got, id, physical)
	}
	if loc, ok := a.Locate(id); !ok || loc.File != physical {
		t.Fatalf("configured sibling lookup = %+v, %v", loc, ok)
	}
}

func TestBunChildIdentityEscapingAndOccurrence(t *testing.T) {
	parent := "bun:name%3A%3Awith space.test.ts"
	first := childIdentity(parent, "test", "title::a b+@#", 12, 1)
	want := parent + "::test:title%3A%3Aa+b%2B%40%23@12#1"
	if first != want {
		t.Fatalf("child identity = %q; want %q", first, want)
	}
	second := childIdentity(parent, "test", "title::a b+@#", 12, 2)
	if second != strings.TrimSuffix(want, "1")+"2" {
		t.Fatalf("second occurrence = %q", second)
	}
	if suite := childIdentity(parent, "suite", "group", 7, 1); suite != parent+"::suite:group@7#1" {
		t.Fatalf("suite identity = %q", suite)
	}
}

func TestBunFileIdentityReservedCharacters(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct{ name, id string }{
		{"literal:.test.ts", "bun:literal%3A.test.ts"},
		{"literal%3A.test.ts", "bun:literal%253A.test.ts"},
		{"literal%.test.ts", "bun:literal%25.test.ts"},
		{"literal%25.test.ts", "bun:literal%2525.test.ts"},
		{"a.test.ts::test:foo@2#1", "bun:a.test.ts%3A%3Atest%3Afoo@2#1"},
	} {
		id, _, err := fileIdentity(root, tc.name)
		if err != nil || id != tc.id || fileDisplayName(id) != tc.name {
			t.Fatalf("identity for %q = %q, display=%q, err=%v", tc.name, id, fileDisplayName(id), err)
		}
		if id == childIdentity("bun:a.test.ts", "test", "foo", 2, 1) || id == runtimeID {
			t.Fatalf("file identity collides with a generated node: %q", id)
		}
	}
}

func TestBunCaseAliasedPaths(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "case-project")
	writeBunFiles(t, root, map[string]string{
		"package.json": bunScriptPackage(t, "bun test"), "Case.test.ts": "",
	})
	alias := filepath.Join(base, "CASE-PROJECT")
	if _, err := os.Stat(alias); errors.Is(err, os.ErrNotExist) {
		t.Skip("case-sensitive filesystem")
	} else if err != nil {
		t.Fatal(err)
	}
	canonical, err := canonicalPath(filepath.Join(root, "Case.test.ts"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"Case.test.ts", "CASE.TEST.TS", canonical} {
		id, abs, err := fileIdentity(alias, path)
		if err != nil || id != "bun:Case.test.ts" || abs != canonical {
			t.Fatalf("case-aliased identity for %q = %q, %q, %v", path, id, abs, err)
		}
	}
	var events []event.Event
	if err := New().Discover(context.Background(), alias, func(e event.Event) { events = append(events, e) }); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].NodeID != "bun:Case.test.ts" || events[0].Location.File != canonical {
		t.Fatalf("case-aliased discovery: %+v", events)
	}
}

func TestBunLinkedDirectoryDiscovery(t *testing.T) {
	base := t.TempDir()
	root, external := filepath.Join(base, "project"), filepath.Join(base, "external")
	writeBunFiles(t, root, map[string]string{"package.json": "{}"})
	writeBunFiles(t, external, map[string]string{
		"native.test.ts":         "import {test} from 'bun:test';test('linked',()=>{});",
		".hidden/hidden.test.ts": "import 'bun:test';",
		"vendor/vendor.test.ts":  "import 'bun:test';",
		"dist/dist.test.ts":      "import 'bun:test';",
	})
	for _, name := range []string{"tests", "another"} {
		if err := os.Symlink(external, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(root, filepath.Join(external, "cycle")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "missing"), filepath.Join(root, "dangling")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	a := New()
	var nodes []event.Event
	if err := a.Discover(ctx, root, func(e event.Event) { nodes = append(nodes, e) }); err != nil {
		t.Fatal(err)
	}
	source, err := canonicalPath(filepath.Join(external, "native.test.ts"))
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 1 || nodes[0].NodeID != "bun:../external/native.test.ts" || nodes[0].Location.File != source {
		t.Fatalf("directory aliases/cycle duplicated or lost source roots: %+v", nodes)
	}
	if detected, ok := a.Detect(root); !ok || detected.RootDir != root {
		t.Fatalf("native import behind directory link was not detected at its project root: %+v, %v", detected, ok)
	}
	writeBunFiles(t, external, map[string]string{"native.test.ts": "export {};"})
	if detected, ok := New().Detect(root); ok {
		t.Fatalf("excluded directories behind links supplied detection evidence: %+v", detected)
	}
}

func TestBunLinkedDirectoryCancellation(t *testing.T) {
	base := t.TempDir()
	root, external := filepath.Join(base, "project"), filepath.Join(base, "external")
	writeBunFiles(t, root, map[string]string{"package.json": "{}"})
	writeBunFiles(t, external, map[string]string{"only.test.ts": "import 'bun:test';"})
	if err := os.Symlink(external, filepath.Join(root, "tests")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var nodes []event.Event
	err := New().Discover(ctx, root, func(e event.Event) {
		nodes = append(nodes, e)
		cancel()
	})
	if !errors.Is(err, context.Canceled) || len(nodes) != 1 || nodes[0].NodeID != "bun:../external/only.test.ts" {
		t.Fatalf("last-file cancellation through linked directory: err=%v nodes=%+v", err, nodes)
	}
}

package bun

import (
	"path/filepath"
	"testing"
)

func TestDetectBunModuleLexicalEvidence(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   bool
	}{
		{"line comment", "// import {test} from 'bun:test'\nimport {test} from 'vitest';", false},
		{"block comment", `/* export { test } from "bun:test"; */ import {test} from 'vitest';`, false},
		{"multiline comment", "/* example:\nrequire('bun:test')\n*/ import {test} from 'vitest';", false},
		{"double quoted text", `const example = "import {test} from 'bun:test'";`, false},
		{"single quoted text", `const example = 'require("bun:test")';`, false},
		{"escaped quote in text", `const example = "escaped \"; import('bun:test')";`, false},
		{"escaped backslash in text", `const example = "\\ import('bun:test')";`, false},
		{"template text", "const example = `import {test} from 'bun:test'`;", false},
		{"escaped template delimiter", "const example = `escaped \\`; require('bun:test')`;", false},
		{"nested template text", "const example = `outer ${`import('bun:test')`} tail`;", false},
		{"template interpolation braces", "const example = `outer ${{label: '}'}} require('bun:test')`;", false},
		{"regexp text", `const pattern = /import {test} from 'bun:test'/;`, false},
		{"regexp escapes and class", `const pattern = /[\/]require('bun:test')/g;`, false},
		{"regexp after return", `function example() { return /import('bun:test')/; }`, false},
		{"regexp after condition", `if (ready()) /require('bun:test')/.test(source);`, false},
		{"member require", `loader.require('bun:test');`, false},
		{"member import", `loader?.import('bun:test');`, false},
		{"other module", `import {test} from 'vitest';`, false},
		{"adjacent static comments", `import/* before clause */{test}/* before from */from/* before module */'bun:test';`, true},
		{"commented dynamic import", "const tests = import /* one */ (\n/* two */ 'bun:test' /* three */\n);", true},
		{"commented require", `const tests = require/**/(/**/'bun:test'/**/);`, true},
		{"commented export", `export/* one */{test}/* two */from/* three */"bun:test";`, true},
		{"multiline namespace", "import\n* /* alias */ as tests\nfrom\n'bun:test';", true},
		{"multiline type export", "export type\n{ TestOptions }\nfrom\n'bun:test';", true},
		{"contextual default binding", `import type from 'bun:test';`, true},
		{"side effect with comments", `import/**/'bun:test';`, true},
		{"require in interpolation", "const label = `${require('bun:test')}`;", true},
		{"nested import interpolation", "const label = `outer ${`inner ${await import('bun:test')}`}`;", true},
		{"real import after misleading string", `const example = "import('vitest')"; import {test} from 'bun:test';`, true},
		{"real import after regexp", `const pattern = /import('vitest')/; import {test} from 'bun:test';`, true},
		{"real import after division", `const ratio = 8 / 2; import {test} from 'bun:test';`, true},
		{"real import after template", "const label = `example ${`nested`} text`; import {test} from 'bun:test';", true},
		{"real import after escaped string", `const label = "escaped \" quote"; import {test} from 'bun:test';`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json":       `{"scripts":{"test":"vitest --run"},"devDependencies":{"vitest":"*"}}`,
				"tests/case.test.ts": tc.source,
			})
			got, ok := New().Detect(filepath.Join(root, "tests"))
			if ok != tc.want || ok && got.RootDir != root {
				t.Fatalf("Detect = %+v, %v; want detected=%v at %s", got, ok, tc.want, root)
			}
		})
	}
}

func TestDetectBunJSXAndTrailingCommaEvidence(t *testing.T) {
	// Module-loading boundary exception: these source fixtures intentionally
	// contain dynamic imports. Detect inspects the text without loading modules.
	cases := []struct {
		name   string
		source string
		ext    string
		want   bool
	}{
		{"JSX text", `const view = <code>require("bun:test")</code>;`, ".tsx", false},
		{"JSX import text", `const view = <code>import("bun:test",)</code>;`, ".tsx", false},
		{"JSX double quoted attribute", `const view = <code example="require('bun:test')" />;`, ".tsx", false},
		{"JSX single quoted attribute", `const view = <code example='import("bun:test",)' />;`, ".tsx", false},
		{"JSX quoted braces", `const view = <code example="{require('bun:test')}" />;`, ".tsx", false},
		{"JSX adjacent attributes", `const view = <code first="a"second="b">require("bun:test")</code>;`, ".tsx", false},
		{"JSX adjacent spread attribute", `const view = <code{...props}>require("bun:test")</code>;`, ".tsx", false},
		{"nested JSX text and attributes", `const view = <><section><code example='require("bun:test")'>import("bun:test")</code></section></>;`, ".tsx", false},
		{"JSX string expression", `const view = <code>{"require('bun:test')"}</code>;`, ".tsx", false},
		{"JSX commented expression", `const view = <code>{/* require('bun:test') */}</code>;`, ".tsx", false},
		{"JSX regexp expression", `const view = <code>{/require('bun:test')/.source}</code>;`, ".tsx", false},
		{"JSX template text expression", "const view = <code>{`require('bun:test')`}</code>;", ".tsx", false},
		{"JSX child expression", `const view = <code>{require("bun:test")}</code>;`, ".tsx", true},
		{"JSX attribute expression", `const view = <code example={require("bun:test")} />;`, ".tsx", true},
		{"JSX spread expression", `const view = <code {...require("bun:test")} />;`, ".tsx", true},
		{"nested JSX import expression", `const view = <><section><code>{await import("bun:test",)}</code></section></>;`, ".tsx", true},
		{"JSX inside attribute expression", `const view = <Outer child={<Inner>{require("bun:test")}</Inner>} />;`, ".tsx", true},
		{"JSX nested expression braces", `const view = <code>{({load() { return require("bun:test"); }}).load()}</code>;`, ".tsx", true},
		{"JSX template interpolation", "const view = <code>{`result: ${require('bun:test')}`}</code>;", ".tsx", true},
		{"JSX after conditional", `const view = ready && <code>{require("bun:test")}</code>;`, ".tsx", true},
		{"import after JSX text", `const view = <code>require("vitest")</code>; import {test} from "bun:test";`, ".tsx", true},
		{"comparison before require", `const smaller = left < right; const tests = require("bun:test");`, ".ts", true},
		{"comparison with quoted evidence", `const smaller = left < "require('bun:test')";`, ".ts", false},
		{"generic call", `const tests = identity<unknown>(require("bun:test"));`, ".ts", true},
		{"object spread module call", `const tests = {...require("bun:test")};`, ".ts", true},
		{"generic arrow", `const load = <T,>(value: T) => require("bun:test");`, ".tsx", true},
		{"constrained generic arrow", `const load = <T extends {name: string}>(value: T) => require("bun:test");`, ".ts", true},
		{"type assertion", `const tests = <TestModule>require("bun:test");`, ".ts", true},
		{"generic arrow regexp", `const check = <T,>(value: T) => /require('bun:test')/.test(String(value));`, ".tsx", false},
		{"dynamic import trailing comma", `const {test} = await import("bun:test",);`, ".ts", true},
		{"dynamic import multiline trailing comma", "const {test} = await import(\n'bun:test',\n);", ".ts", true},
		{"dynamic import commented trailing comma", `const tests = import(/* module */"bun:test"/* comma */,/* close */);`, ".ts", true},
		{"require trailing comma", `const {test} = require("bun:test",);`, ".ts", true},
		{"require multiline trailing comma", "const {test} = require(\n'bun:test',\n);", ".ts", true},
		{"commented trailing comma call", `/* const tests = import("bun:test",); */`, ".ts", false},
		{"quoted trailing comma call", `const example = 'import("bun:test",)';`, ".ts", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json":             `{"scripts":{"test":"vitest --run"},"devDependencies":{"vitest":"*"}}`,
				"tests/case.test" + tc.ext: tc.source,
			})
			got, ok := New().Detect(filepath.Join(root, "tests"))
			if ok != tc.want || ok && got.RootDir != root {
				t.Fatalf("Detect = %+v, %v; want detected=%v at %s", got, ok, tc.want, root)
			}
		})
	}
}

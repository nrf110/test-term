package bun

import (
	"strconv"
	"strings"
	"testing"
)

func TestDetectBunModuleLexicalEvidence(t *testing.T) {
	// Module-loading boundary exception: these source fixtures intentionally
	// contain dynamic imports. Detect reads them without loading modules.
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
		{"regexp after statement block", `if (ready()) {} /require('bun:test')/.test(source);`, false},
		{"regexp after nested statement block", `if (ready()) { const options = {nested: {value: 2}}; } /require('bun:test')/.test(source);`, false},
		{"regexp after function declaration", `function example() { return {value: () => 2}; } /require('bun:test')/.test(source);`, false},
		{"regexp after nested function declaration", `const example = function () { function inner() {} /require('bun:test')/.test(source); };`, false},
		{"regexp after arrow statement block", `const example = () => { if (ready()) {} /require('bun:test')/.test(source); };`, false},
		{"regexp after standalone block", `{ const value = {}; } /require('bun:test')/.test(source);`, false},
		{"regexp after try catch block", `try {} catch (error) {} /require('bun:test')/.test(source);`, false},
		{"regexp after optional catch binding", `try {} catch {} /require('bun:test')/.test('');`, false},
		{"regexp after label block", `label: {} /require('bun:test')/.test('');`, false},
		{"regexp after switch case block", `switch (value) { case 0: {} /require('bun:test')/.test(''); }`, false},
		{"regexp after conditional switch case", `switch (value) { case ready ? 1 : 2: {} /require('bun:test')/.test(''); }`, false},
		{"regexp after class declaration", `class Example { value() { return {}; } } /require('bun:test')/.test(source);`, false},
		{"regexp after extended class declaration", `class Example extends function () {} {} /require('bun:test')/.test(source);`, false},
		{"regexp after ASI function declaration", "const value=1\nfunction helper(){}\n/require('bun:test')/.test('');", false},
		{"regexp after commented ASI declaration", "const value=1/*\n*/function helper(){}\n/require('bun:test')/.test('');", false},
		{"regexp after ASI class declaration", "const value=1\nclass Example{}\n/require('bun:test')/.test('');", false},
		{"regexp after for await block", `async function f(){for await(const v of []){} /require('bun:test')/.test('');}`, false},
		{"regexp after for await body", `async function f(){for /* loop */ await /* iteration */ (const v of []) /require('bun:test')/.test('');}`, false},
		{"regexp inside static initialization block", `class Example{static{if(true)/require('bun:test')/.test('');}}`, false},
		{"regexp after static initialization condition block", `class Example{static{if(true){} /require('bun:test')/.test('');}}`, false},
		{"LS line comment ends", "// example\u2028const {test} = require('bun:test');", true},
		{"PS line comment ends", "// example\u2029const {test} = require('bun:test');", true},
		{"CR line comment ends", "// example\rconst {test} = require('bun:test');", true},
		{"LS leaves following comment opaque", "// example\u2028// require('bun:test')", false},
		{"PS leaves following string opaque", "// example\u2029const example = \"require('bun:test')\";", false},
		{"LS regexp text remains opaque", "const pattern = /require('bun:test')/;\u2028const value = 1;", false},
		{"PS after regexp permits import", "const pattern = /example/;\u2029require('bun:test');", true},
		{"LS inside string stays opaque", "const example = \"prefix\u2028require('bun:test')\";", false},
		{"PS inside string stays opaque", "const example = \"prefix\u2029require('bun:test')\";", false},
		{"member require", `loader.require('bun:test');`, false},
		{"member import", `loader?.import('bun:test');`, false},
		{"other module", `import {test} from 'vitest';`, false},
		{"adjacent static comments", `import/* before clause */{test}/* before from */from/* before module */'bun:test';`, true},
		{"commented dynamic import", "const tests = import /* one */ (\n/* two */ 'bun:test' /* three */\n);", true},
		{"commented require", `const tests = require/**/(/**/'bun:test'/**/);`, true},
		{"commented export", `export/* one */{test}/* two */from/* three */"bun:test";`, true},
		{"multiline namespace", "import\n* /* alias */ as tests\nfrom\n'bun:test';", true},
		{"quoted export namespace alias", `export * as "native tests" from "bun:test";`, true},
		{"quoted namespace import binding is invalid", `import * as "native tests" from "bun:test";`, false},
		{"quoted namespace alias from other module", `export * as "bun:test" from "vitest";`, false},
		{"multiline type export", "export type\n{ TestOptions }\nfrom\n'bun:test';", true},
		{"contextual default binding", `import type from 'bun:test';`, true},
		{"contextual default and named binding", `import type, {test} from 'bun:test';`, true},
		{"contextual default and namespace binding", `import type, * as tests from 'bun:test';`, true},
		{"contextual default commented comma", `import type /* binding */, /* names */ {test} from 'bun:test';`, true},
		{"type only named binding", `import type {TestOptions} from 'bun:test';`, true},
		{"type only namespace binding", `import type * as tests from 'bun:test';`, true},
		{"contextual default nonnative binding", `import type, {test} from 'vitest';`, false},
		{"side effect with comments", `import/**/'bun:test';`, true},
		{"require in interpolation", "const label = `${require('bun:test')}`;", true},
		{"nested import interpolation", "const label = `outer ${`inner ${await import('bun:test')}`}`;", true},
		{"real import after misleading string", `const example = "import('vitest')"; import {test} from 'bun:test';`, true},
		{"real import after regexp", `const pattern = /import('vitest')/; import {test} from 'bun:test';`, true},
		{"real import after division", `const ratio = 8 / 2; import {test} from 'bun:test';`, true},
		{"division continues across newline", "const ratio=8\n/2;require('bun:test');", true},
		{"function expression continues across newline", "const ratio=\nfunction helper(){}\n/2;require('bun:test');", true},
		{"static field object division", `class Example{static ratio={valueOf:()=>8}/2;}require('bun:test');`, true},
		{"for await executable body", `async function f(){for await(const v of []){require('bun:test');}}`, true},
		{"real import after object division", `const ratio = {valueOf: () => 2} / 2; const {test} = require('bun:test'); test('native', () => {});`, true},
		{"real import after conditional object division", `const ratio=false?0:{valueOf:()=>4}/2;const {test}=require('bun:test');test('native',()=>{});`, true},
		{"real import after nested conditional object division", `const ratio=false?0:true?{valueOf:()=>4}:{valueOf:()=>8}/2;require('bun:test');`, true},
		{"real import after conditional array object division", `const ratio=false?0:[{valueOf:()=>4}][0]/2;require('bun:test');`, true},
		{"real import after catch member division", `const ratio=({catch:()=>8}).catch()/2;const {test}=require('bun:test');test('native',()=>{});`, true},
		{"real import after optional catch member division", `const ratio=({catch:()=>8})?.catch()/2;require('bun:test');`, true},
		{"real import after optional called catch member division", `const ratio=({catch:()=>8}).catch?.()/2;require('bun:test');`, true},
		{"real import after if member division", `const ratio=({if:()=>8}).if()/2;require('bun:test');`, true},
		{"real import after optional for member division", `const ratio=({for:()=>8})?.for()/2;require('bun:test');`, true},
		{"real import after control named object method division", `const ratio=({catch(){return 8;}}).catch()/2;require('bun:test');`, true},
		{"real import after nested object division", `const ratio = {nested: {value: 2}, valueOf: () => 2} / 2; require('bun:test');`, true},
		{"real import after object method division", `const ratio = {valueOf() { return 2; }} / 2; require('bun:test');`, true},
		{"real import after object function division", `const ratio = {valueOf: function () { return 2; }} / 2; require('bun:test');`, true},
		{"real import after function expression division", `const ratio = function () { return {}; } / 2; require('bun:test');`, true},
		{"real import after returning object division", `function ratio() { return {valueOf: () => 2} / 2; } require('bun:test');`, true},
		{"real import after arrow returning object division", `const ratio = (() => ({valueOf: () => 2}))() / 2; require('bun:test');`, true},
		{"real import after class expression division", `const ratio = class { value() { return {}; } } / 2; require('bun:test');`, true},
		{"real import after class property object division", `const ratio = {class: {value: 2}} / 2; require('bun:test');`, true},
		{"real import after class property method division", `const ratio = {class() { return 2; }} / 2; require('bun:test');`, true},
		{"real import after template", "const label = `example ${`nested`} text`; import {test} from 'bun:test';", true},
		{"real import after escaped string", `const label = "escaped \" quote"; import {test} from 'bun:test';`, true},
		{"hex escaped static module", `import {test} from "\x62un:test";`, true},
		{"unicode escaped side effect module", `import "\u0062un:test";`, true},
		{"braced unicode escaped export module", `export {test} from "\u{62}un:test";`, true},
		{"hex escaped dynamic module", `const tests = import("\x62un:test");`, true},
		{"unicode escaped dynamic module", `const tests = import("\u0062un:test", {});`, true},
		{"braced unicode escaped require module", `const tests = require("\u{62}un:test");`, true},
		{"hex escaped require module", `const tests = require("\x62un:test");`, true},
		{"unicode escaped export module", `export {test} from "\u0062un:test";`, true},
		{"identity escaped module", `const tests = require("bun\:test");`, true},
		{"LF continuation module", "import 'bu\\\nn:test';", true},
		{"CRLF continuation module", "export {test} from 'bun:\\\r\ntest';", true},
		{"unicode continuation module", "const tests = require('bun:\\\u2028test');", true},
		{"standard escape is not identity escape", `require("\bun:test");`, false},
		{"escaped tab differs", `import "bun:\ttest";`, false},
		{"escaped backslash differs", `import "\\x62un:test";`, false},
		{"escaped nonnative module", `import "\x76itest";`, false},
		{"invalid hex escape", `import "\x6Zun:test";`, false},
		{"invalid unicode escape", `require("\u00Q2un:test");`, false},
		{"invalid empty braced escape", `import("\u{}bun:test");`, false},
		{"out of range unicode escape", `export {test} from "\u{110062}un:test";`, false},
		{"escaped quote keeps string opaque", `const example = "prefix \"require('\x62un:test')";`, false},
		{"escaped quote keeps template opaque", "const example = `require('\\u0062un:test')`;", false},
		{"raw newline is not continuation", "import 'bu\nn:test';", false},
		{"BOM before import", "\ufeffimport {test} from 'bun:test';", true},
		{"BOM between tokens", "const tests = require\ufeff(\ufeff'bun:test');", true},
		{"native unicode whitespace", "import\u00a0'bun:test';", true},
		{"BOM inside template expression", "const view = `${\ufeffrequire('bun:test')}`;", true},
		{"BOM after regexp", "const pattern = /example/\ufeff; require('bun:test');", true},
		{"BOM after number", "const count = 1\ufeff; require('bun:test');", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json":       `{"scripts":{"test":"vitest --run"},"devDependencies":{"vitest":"*"}}`,
				"tests/case.test.ts": tc.source,
			})
			got, ok := New().Detect(root)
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
		{"JSX opening tag block comment", `const view=<code /* note */>require('bun:test')</code>;`, ".tsx", false},
		{"JSX closing tag block comment", `const view=<code>require('bun:test')</code /* note */>;`, ".tsx", false},
		{"JSX opening tag line comment", "const view=<code // note\n>require('bun:test')</code>;", ".tsx", false},
		{"JSX closing tag line comment", "const view=<code>require('bun:test')</code // note\n>;", ".tsx", false},
		{"JSX tag comment containing module syntax", `const view=<code /* require('bun:test') */>plain text</code>;`, ".tsx", false},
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
		{"generic JSX text", `const view = <Code<string>>require("bun:test")</Code>;`, ".tsx", false},
		{"generic JSX spaced type arguments", `const view=<Code <string>>require('bun:test')</Code>;`, ".tsx", false},
		{"generic JSX commented type arguments", `const view=<Code /* type */ <string>>require('bun:test')</Code>;`, ".tsx", false},
		{"generic JSX newline type arguments", "const view=<Code\n<string>>require('bun:test')</Code>;", ".tsx", false},
		{"generic JSX line comment before type arguments", "const view=<Code // type\n<string>>require('bun:test')</Code>;", ".tsx", false},
		{"JSX extends attribute is not generic arrow", `const view=<Code extends="unknown">require('bun:test')</Code>;`, ".tsx", false},
		{"generic JSX import text", `const view = <Code<string>>import("bun:test", {})</Code>;`, ".tsx", false},
		{"nested generic JSX text", `const view = <Code<Map<string, Array<number>>>>require("bun:test")</Code>;`, ".tsx", false},
		{"generic nested JSX text", `const view = <Outer<Array<string>>><Code<Map<string, number>>>require("bun:test")</Code></Outer>;`, ".tsx", false},
		{"generic self closing JSX quoted attribute", `const view = <Code<Array<string>> example='require("bun:test")' />;`, ".tsx", false},
		{"generic JSX function type", `const view = <Code<() => Map<string, number>>>require("bun:test")</Code>;`, ".tsx", false},
		{"generic JSX quoted type", `const view = <Code<"require('bun:test')">>import("bun:test")</Code>;`, ".tsx", false},
		{"generic JSX comments", `const view = <Code</* > */ Array<string>>>require("bun:test")</Code>;`, ".tsx", false},
		{"generic JSX LS line comment", "const view = <Code<// example\u2028string>>require('bun:test')</Code>;", ".tsx", false},
		{"generic JSX PS line comment", "const view = <Code<// example\u2029string>>require('bun:test')</Code>;", ".tsx", false},
		{"generic JSX CR line comment", "const view = <Code<// example\rstring>>require('bun:test')</Code>;", ".tsx", false},
		{"generic JSX nested template type", "const view = <Code<`${`>`}`>>require(\"bun:test\")</Code>;", ".tsx", false},
		{"generic JSX deeper nested template type", "const view = <Code<`outer${`inner${`>`}`}`>>import('bun:test')</Code>;", ".tsx", false},
		{"generic JSX template type quoted brace", "const view = <Code<`${\"}\"}`>>require('bun:test')</Code>;", ".tsx", false},
		{"generic JSX template type escaped delimiter", "const view = <Code<`\\`>${`>`}`>>require('bun:test')</Code>;", ".tsx", false},
		{"JSX NBSP before opening end", "const view = <code\u00a0>require('bun:test')</code>;", ".tsx", false},
		{"JSX NBSP before closing end", "const view = <code>require('bun:test')</code\u00a0>;", ".tsx", false},
		{"JSX NBSP around attribute equals", "const view = <code example\u00a0=\u00a0\"require('bun:test')\"\u00a0/>;", ".tsx", false},
		{"JSX NBSP boolean attribute", "const view = <code\u00a0active\u00a0>require('bun:test')</code>;", ".tsx", false},
		{"JSX PS before opening end", "const view = <code\u2029>require('bun:test')</code>;", ".tsx", false},
		{"JS loader NBSP text", "const view = <code\u00a0>require('bun:test')</code>;", ".js", false},
		{"JSX loader NBSP text", "const view = <code\u00a0>require('bun:test')</code>;", ".jsx", false},
		{"JS loader JSX text", `const view = <code>require("bun:test")</code>;`, ".js", false},
		{"JSX loader text", `const view = <code>require("bun:test")</code>;`, ".jsx", false},
		{"JSX child expression", `const view = <code>{require("bun:test")}</code>;`, ".tsx", true},
		{"JSX attribute expression", `const view = <code example={require("bun:test")} />;`, ".tsx", true},
		{"JSX tag comments preserve child import", `const view=<code /* note */>{require('bun:test')}</code /* note */>;`, ".tsx", true},
		{"JSX tag comments preserve attribute import", `const view=<code /* note */ value /* name */ = /* value */ {require('bun:test')} />;`, ".tsx", true},
		{"JSX spread expression", `const view = <code {...require("bun:test")} />;`, ".tsx", true},
		{"nested JSX import expression", `const view = <><section><code>{await import("bun:test",)}</code></section></>;`, ".tsx", true},
		{"JSX inside attribute expression", `const view = <Outer child={<Inner>{require("bun:test")}</Inner>} />;`, ".tsx", true},
		{"JSX nested expression braces", `const view = <code>{({load() { return require("bun:test"); }}).load()}</code>;`, ".tsx", true},
		{"JSX template interpolation", "const view = <code>{`result: ${require('bun:test')}`}</code>;", ".tsx", true},
		{"generic JSX executable container", `const view = <Code<string>>{require("bun:test")}</Code>;`, ".tsx", true},
		{"generic JSX trivia preserves executable container", `const view=<Code /* type */ <string>>{require('bun:test')}</Code>;`, ".tsx", true},
		{"generic JSX trivia preserves executable attribute", "const view=<Code\n<string> value={require('bun:test')} />;", ".tsx", true},
		{"nested generic executable container", `const view = <Outer<Array<string>>><Code<Map<string, number>>>{await import("bun:test", {})}</Code></Outer>;`, ".tsx", true},
		{"generic self closing executable attribute", `const view = <Code<Map<string, number>> value={require("bun:test")} />;`, ".tsx", true},
		{"generic JSX after self closing child", `const view = <Outer<string>><Code<Array<string>> />{require("bun:test")}</Outer>;`, ".tsx", true},
		{"generic JSX BOM container", "const view = <Code<string>>{\ufeffrequire('bun:test')}</Code>;", ".tsx", true},
		{"generic JSX nested template executable container", "const view = <Code<`${`>`}`>>{require('bun:test')}</Code>;", ".tsx", true},
		{"generic JSX LS comment executable container", "const view = <Code<// example\u2028string>>{require('bun:test')}</Code>;", ".tsx", true},
		{"generic JSX PS comment executable attribute", "const view = <Code<// example\u2029string> value={require('bun:test')} />;", ".tsx", true},
		{"JSX LS comment executable container", "const view = <code>{// example\u2028require('bun:test')}</code>;", ".tsx", true},
		{"JSX PS comment executable container", "const view = <code>{// example\u2029require('bun:test')}</code>;", ".tsx", true},
		{"JSX NBSP executable container", "const view = <code\u00a0>{require('bun:test')}</code\u00a0>;", ".tsx", true},
		{"JSX NBSP executable attribute", "const view = <code\u00a0value\u00a0=\u00a0{require('bun:test')}\u00a0/>;", ".tsx", true},
		{"JS loader executable container", `const view = <code>{require("bun:test")}</code>;`, ".js", true},
		{"JSX loader executable container", `const view = <code>{require("bun:test")}</code>;`, ".jsx", true},
		{"JSX after conditional", `const view = ready && <code>{require("bun:test")}</code>;`, ".tsx", true},
		{"import after JSX text", `const view = <code>require("vitest")</code>; import {test} from "bun:test";`, ".tsx", true},
		{"comparison before require", `const smaller = left < right; const tests = require("bun:test");`, ".ts", true},
		{"comparison with quoted evidence", `const smaller = left < "require('bun:test')";`, ".ts", false},
		{"generic call", `const tests = identity<unknown>(require("bun:test"));`, ".ts", true},
		{"object spread module call", `const tests = {...require("bun:test")};`, ".ts", true},
		{"generic arrow", `const load = <T,>(value: T) => require("bun:test");`, ".tsx", true},
		{"constrained generic arrow", `const load = <T extends {name: string}>(value: T) => require("bun:test");`, ".ts", true},
		{"TSX constrained generic arrow closing tag string", `const load=<T extends unknown>(v:T)=>require('bun:test');const close='</T>';const {test}=load(0);test('native',()=>{});`, ".tsx", true},
		{"TSX constrained generic arrow regexp", `const check=<T extends unknown>(v:T)=>/require('bun:test')/.test(String(v));const close='</T>';`, ".tsx", false},
		{"TS non-null assertion before division", `const ratio=[8][0]! /2;const {test}=require('bun:test');test('native',()=>{});`, ".ts", true},
		{"TS generic as assertion before division", `type Id<T>=T;const ratio=8 as Id<number> /2;const {test}=require("bun:test");test("native",()=>{});`, ".ts", true},
		{"TS nested generic assertion before division", `type Id<T>=T;const ratio=8 as Id<Id<number>> /2;require("bun:test");`, ".ts", true},
		{"TS satisfies generic before division", `type Id<T>=T;const ratio=8 satisfies Id<number> /2;require("bun:test");`, ".ts", true},
		{"TS interface before regexp", `interface X {} /require("bun:test")/.test("");`, ".ts", false},
		{"TS enum before regexp", `enum X{A} /require("bun:test")/.test("");`, ".ts", false},
		{"TS ASI interface before regexp", "const n=1\ninterface X {}\n/require('bun:test')/.test('');", ".ts", false},
		{"TS nested enum before regexp", `function check(){enum X{A} /require("bun:test")/.test("");}`, ".ts", false},
		{"TS interface regexp then real require", `interface X {} /require("vitest")/.test("");require("bun:test");`, ".ts", true},
		{"TS interface member before division", `const ratio=({interface:()=>8}).interface()/2;require("bun:test");`, ".ts", true},
		{"TS enum member before division", `const ratio=({enum:()=>8}).enum()/2;require("bun:test");`, ".ts", true},
		{"TSX non-null assertion in expression container", `const view=<Code>{[8][0]! /2}</Code>;require('bun:test');`, ".tsx", true},
		{"JS prefix negation before regexp", `const value=!/require('bun:test')/.test('');`, ".js", false},
		{"TS prefix negation before regexp", `const value=!/require('bun:test')/.test('');`, ".ts", false},
		{"type assertion", `const tests = <TestModule>require("bun:test");`, ".ts", true},
		{"type assertion with closing tag string", `const tests = <NativeTests>require("bun:test"); const close = "</NativeTests>";`, ".ts", true},
		{"MTS type assertion with closing tag string", `const tests = <NativeTests>require("bun:test"); const close = "</NativeTests>";`, ".mts", true},
		{"CTS type assertion with closing tag string", `const tests = <NativeTests>require("bun:test"); const close = "</NativeTests>";`, ".cts", true},
		{"type assertion inside template", "const view = `${<NativeTests>require('bun:test')}`; const close = '</NativeTests>';", ".ts", true},
		{"MJS module", `const tests = require("bun:test");`, ".mjs", true},
		{"CJS module", `const tests = require("bun:test");`, ".cjs", true},
		{"CJS legacy octal require module", `const {test}=require("\142un:test");test('native',()=>{});`, ".cjs", true},
		{"CTS legacy octal require module", `const {test}=require("\142un:test");`, ".cts", true},
		{"JS CommonJS legacy octal require module", `const {test}=require("\142un:test");`, ".js", true},
		{"TS CommonJS legacy octal require module", `const {test}=require("\142un:test");`, ".ts", true},
		{"CJS legacy octal is not hex", `require("\162un:test");`, ".cjs", false},
		{"CJS two digit octal", `require("bun\72test");`, ".cjs", true},
		{"strict CJS native escaped dynamic import", `"use strict";const {test}=await import("\142un:test");test("native",()=>{});`, ".cjs", true},
		{"MJS native escaped require", `const {test}=require("\142un:test");test("native",()=>{});`, ".mjs", true},
		{"CJS native escaped static import", `import {test} from "\142un:test";test("native",()=>{});`, ".cjs", true},
		{"generic arrow regexp", `const check = <T,>(value: T) => /require('bun:test')/.test(String(value));`, ".tsx", false},
		{"dynamic import trailing comma", `const {test} = await import("bun:test",);`, ".ts", true},
		{"dynamic import multiline trailing comma", "const {test} = await import(\n'bun:test',\n);", ".ts", true},
		{"dynamic import commented trailing comma", `const tests = import(/* module */"bun:test"/* comma */,/* close */);`, ".ts", true},
		{"require trailing comma", `const {test} = require("bun:test",);`, ".ts", true},
		{"require multiline trailing comma", "const {test} = require(\n'bun:test',\n);", ".ts", true},
		{"optional bare require", `const {test}=require?.("bun:test");test("native",()=>{});`, ".cjs", true},
		{"optional require trailing comma", `require?.("bun:test",);`, ".cjs", true},
		{"optional require extra argument", `require?.("bun:test",{});`, ".cjs", false},
		{"generic bare require", `const {test}=require<{test:(name:string,cb:()=>void)=>void}>("bun:test");test("native",()=>{});`, ".ts", true},
		{"optional generic require", `require?.<Record<string,unknown>>("bun:test");`, ".ts", true},
		{"generic require trailing comma", `require<Record<string,unknown>>("bun:test",);`, ".ts", true},
		{"generic require extra argument", `require<Record<string,unknown>>("bun:test",{});`, ".ts", false},
		{"member generic require", `loader.require<Record<string,unknown>>("bun:test");`, ".ts", false},
		{"optional member require", `loader?.require("bun:test");`, ".cjs", false},
		{"optional member generic require", `loader?.require<Record<string,unknown>>("bun:test");`, ".ts", false},
		{"member optional require", `loader.require?.("bun:test");`, ".cjs", false},
		{"generic require other module", `require<Record<string,unknown>>("vitest");`, ".ts", false},
		{"generic require is TS only", `require<Record<string,unknown>>("bun:test");`, ".cjs", false},
		{"dynamic import empty options", `const tests = import("bun:test", {});`, ".ts", true},
		{"dynamic import options expression", `const tests = import("bun:test", makeOptions({label: ")", values: [1, 2]}));`, ".ts", true},
		{"dynamic import generic options", `function options<A,B>(){return {};}const {test}=await import('bun:test',options<number,string>());test('native',()=>{});`, ".ts", true},
		{"dynamic import nested generic options", `import('bun:test',options<Map<string,number>,Array<string>>());`, ".ts", true},
		{"dynamic import generic options trailing comma", `import('bun:test',options<number,string>(),);`, ".ts", true},
		{"dynamic import leading assertion options", `const {test}=await import("bun:test",<Record<string,unknown>>{});test("native",()=>{});`, ".ts", true},
		{"dynamic import nested assertion options", `import("bun:test",<Record<string,Record<string,unknown>>>{});`, ".ts", true},
		{"dynamic import consecutive assertions", `import("bun:test",<Record<string,unknown>><Record<string,unknown>>{});`, ".ts", true},
		{"dynamic import nested expression assertion", `import("bun:test",makeOptions(<Record<string,unknown>>{}));`, ".ts", true},
		{"dynamic import conditional assertion", `import("bun:test",ready?<Record<string,unknown>>{}:{});`, ".ts", true},
		{"dynamic import assertion extra argument", `import("bun:test",<Record<string,unknown>>{},{});`, ".ts", false},
		{"dynamic import nested assertion extra argument", `import("bun:test",<Record<string,Record<string,unknown>>>{},{});`, ".ts", false},
		{"dynamic import assertion trailing comma", `import("bun:test",<Record<string,unknown>>{},);`, ".ts", true},
		{"dynamic import JSX child comma options", `function el(){return {};}const {test}=await import("bun:test",<code>{1,2}</code>);test("native",()=>{});`, ".tsx", true},
		{"dynamic import JSX attribute comma options", `function el(){return {};}const {test}=await import("bun:test",<code value={1,2}/>);test("native",()=>{});`, ".tsx", true},
		{"dynamic import nested JSX comma options", `import("bun:test",<><code value={1,2}>{3,4}</code></>);`, ".tsx", true},
		{"dynamic import JSX child extra argument", `import("bun:test",<code>{1,2}</code>,{});`, ".tsx", false},
		{"dynamic import JSX attribute extra argument", `import("bun:test",<code value={1,2}/>,{});`, ".tsx", false},
		{"dynamic import JSX text remains opaque", `import("vitest",<code>require("bun:test")</code>);`, ".tsx", false},
		{"dynamic import JSX child retains native evidence", `import("vitest",<code>{require("bun:test"),2}</code>);`, ".tsx", true},
		{"dynamic import generic options extra argument", `import('bun:test',options<number,string>(),{});`, ".ts", false},
		{"dynamic import comparison comma is extra argument", `import('bun:test',left < middle,right > last);`, ".ts", false},
		{"JS options comparisons are not type arguments", `import('bun:test',left < middle,right > (last));`, ".cjs", false},
		{"dynamic import conditional options", `const tests = import("bun:test", ready ? first : second);`, ".ts", true},
		{"dynamic import parenthesized comma options", `const tests = import("bun:test", (first, second));`, ".ts", true},
		{"dynamic import options trailing comma", `const tests = import("bun:test", {with: {type: "js"}},);`, ".ts", true},
		{"dynamic import options statements", `const tests = await import('bun:test', (() => { return {}; })());`, ".ts", true},
		{"dynamic import options nested function", `const tests = import('bun:test', makeOptions(function () { const options = {}; return options; }));`, ".ts", true},
		{"dynamic import options nested statement blocks", `const tests = import('bun:test', (() => { if (ready()) { return {}; } return {}; })());`, ".ts", true},
		{"dynamic import options statement with trailing comma", `const tests = import('bun:test', (() => { return {}; })(),);`, ".ts", true},
		{"dynamic import tagged template comma options", "const {test}=await import('bun:test', ((...args)=>({}))`${1,2}`);test('native',()=>{});", ".ts", true},
		{"dynamic import nested template options", "const tests=import('bun:test', tag`${`nested ${1,2}`}`);", ".ts", true},
		{"dynamic import template object options", "const tests=import('bun:test', tag`${{values:[1,2]}}`);", ".ts", true},
		{"dynamic import in options interpolation", "const tests=import('vitest', tag`${await import('bun:test')}`);", ".ts", true},
		{"dynamic import interpolation text stays opaque", "const tests=import('vitest', tag`${`require('bun:test')`}`);", ".ts", false},
		{"dynamic import tagged template extra argument", "const tests=import('bun:test', tag`${1,2}`, {});", ".ts", false},
		{"dynamic import outer semicolon", `const tests = import('bun:test', {};);`, ".ts", false},
		{"dynamic import nested statements extra argument", `const tests = import('bun:test', (() => { return {}; })(), {});`, ".ts", false},
		{"dynamic import nonnative options", `const tests = import("vitest", {});`, ".ts", false},
		{"require does not accept import options", `const tests = require("bun:test", {});`, ".ts", false},
		{"dynamic import expression module", `const tests = import("bun:" + "test", {});`, ".ts", false},
		{"dynamic import extra argument", `const tests = import("bun:test", {}, {});`, ".ts", false},
		{"dynamic import missing options", `const tests = import("bun:test", ,);`, ".ts", false},
		{"dynamic import spread options", `const tests = import("bun:test", ...options);`, ".ts", false},
		{"dynamic import unbalanced options", `const tests = import("bun:test", {);`, ".ts", false},
		{"member dynamic import options", `const tests = loader.import("bun:test", {});`, ".ts", false},
		{"quoted dynamic import options", `const example = 'import("bun:test", {})';`, ".ts", false},
		{"commented dynamic import options", `/* import("bun:test", {}) */`, ".ts", false},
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
			got, ok := New().Detect(root)
			if ok != tc.want || ok && got.RootDir != root {
				t.Fatalf("Detect = %+v, %v; want detected=%v at %s", got, ok, tc.want, root)
			}
		})
	}
}

func TestDetectBunLongComparisonOptions(t *testing.T) {
	comparisons := "a" + strings.Repeat("<a", 10000)
	for _, tc := range []struct {
		name   string
		source string
		want   bool
	}{
		{"single options argument", `let a=0;function unused(){return import("bun:test",` + comparisons + `);}`, true},
		{"comparison keeps extra comma boundary", `let a=0;function unused(){return import("bun:test",` + comparisons + `,{});}`, false},
		{"comparison before real evidence", `let a=0;function unused(){return import("vitest",` + comparisons + `);}require("bun:test");`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{"case.test.ts": tc.source})
			if _, got := New().Detect(root); got != tc.want {
				t.Fatalf("Detect = %v; want %v", got, tc.want)
			}
		})
	}
}

func BenchmarkBunComparisonEvidence(b *testing.B) {
	for _, count := range []int{1000, 10000} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			source := `let a=0;function unused(){return import("bun:test",a` + strings.Repeat("<a", count) + `);}`
			b.ReportAllocs()
			b.SetBytes(int64(len(source)))
			b.ResetTimer()
			for range b.N {
				if !importsBunTests(source, "case.test.ts") {
					b.Fatal("native import was not detected")
				}
			}
		})
	}
}

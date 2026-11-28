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
		{"regexp after debugger ASI", "debugger\n/require('bun:test')/.test('');", false},
		{"regexp after commented debugger ASI", "debugger/*\n*/ /require('bun:test')/.test('');", false},
		{"regexp after break ASI", "while(true){break\n/require('bun:test')/.test('');}", false},
		{"regexp after continue ASI", "for(let i=0;i<1;i++){continue\n/require('bun:test')/.test('');}", false},
		{"regexp after labeled break ASI", "outer:while(true){break outer\n/require('bun:test')/.test('');}", false},
		{"regexp after labeled continue ASI", "outer:for(let i=0;i<1;i++){continue outer\n/require('bun:test')/.test('');}", false},
		{"regexp after return ASI block", "function example(){return\n{}\n/require('bun:test')/.test('');}", false},
		{"regexp after commented return ASI block", "function example(){return/*\n*/{}\n/require('bun:test')/.test('');}", false},
		{"return ASI preserves following module call", "function example(){return\n{}\n/require('vitest')/.test('');}require('bun:test');", true},
		{"same line return object keeps division", "function example(){return{}\n/2;}require('bun:test');", true},
		{"function property does not start signature", `const holder={function:0};if(true){} /require('bun:test')/.test('');`, false},
		{"function method is a real statement body", `const holder={function(){if(true){} /require('bun:test')/.test('');}};`, false},
		{"function property preserves executable initializer", `const holder={function:require('bun:test')};`, true},
		{"computed property preserves executable key", `const holder={[require('bun:test')]:0};`, true},
		{"debugger member keeps multiline division", "const ratio=({debugger:8}).debugger\n/2;require('bun:test');", true},
		{"break member keeps multiline division", "const ratio=({break:8}).break\n/2;require('bun:test');", true},
		{"continue member keeps multiline division", "const ratio=({continue:8}).continue\n/2;require('bun:test');", true},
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
		{"private member require", `class Example{#require(value){return value;}load(){return this.#require('bun:test');}}new Example().load();`, false},
		{"private optional member require", `class Example{#require(value){return value;}load(){return this.#require?.('bun:test');}}`, false},
		{"private control keyword keeps division", `class Example{#if(){return 8;}load(){const ratio=this.#if()/2;require('bun:test');}}`, true},
		{"private declaration keyword keeps division", `class Example{#class(){return 8;}load(){const ratio=this.#class()/2;require('bun:test');}}`, true},
		{"other module", `import {test} from 'vitest';`, false},
		{"adjacent static comments", `import/* before clause */{test}/* before from */from/* before module */'bun:test';`, true},
		{"commented dynamic import", "const tests = import /* one */ (\n/* two */ 'bun:test' /* three */\n);", true},
		{"commented require", `const tests = require/**/(/**/'bun:test'/**/);`, true},
		{"parenthesized require callee", `const {test}=(require)('bun:test');test('native',()=>{});`, true},
		{"nested parenthesized require callee", `const {test}=((/* direct */require))('bun:test',);`, true},
		{"parenthesized optional require callee", `(require)?.('bun:test');`, true},
		{"parenthesized require in template container", "const text=`${(require)('bun:test')}`;", true},
		{"nested template parenthesized require", "const text=`outer ${`inner ${(require)('bun:test')}`}`;", true},
		{"parenthesized member is not bare require", `(loader.require)('bun:test');`, false},
		{"parenthesized optional member is not bare require", `(loader?.require)('bun:test');`, false},
		{"parenthesized sequence is not direct require", `(other,require)('bun:test');`, false},
		{"require passed to another callee is not direct require", `function ignore(value){return ()=>{};} ignore(require)('bun:test');`, false},
		{"nested require argument is not direct require", `ignore(((require)))('bun:test');`, false},
		{"require control condition is not a callee group", `if(require)('bun:test');`, false},
		{"nested require control condition is not a callee group", `if((require))('bun:test');`, false},
		{"require callee after control condition", `if(enabled)(require)('bun:test');`, true},
		{"parenthesized require ignores extra argument", `(require)('bun:test',{});`, true},
		{"parenthesized require member is not direct call", `(require).call(null,'bun:test');`, false},
		{"parenthesized require used as computed member", `loader[(require)]('bun:test');`, false},
		{"escaped bare require identifier", `const {test}=requ\u0069re('bun:test');test('native',()=>{});`, true},
		{"braced escaped require identifier", `const {test}=\u{72}equire('bun:test');`, true},
		{"escaped optional require identifier", `requ\u{69}re?.('bun:test');`, true},
		{"escaped require member is not bare", `loader.requ\u0069re('bun:test');`, false},
		{"escaped require optional member is not bare", `loader?.requ\u0069re('bun:test');`, false},
		{"escaped require property is not a call", `const holder={requ\u0069re:'bun:test'};`, false},
		{"escaped require literal is opaque", `const example="requ\\u0069re('bun:test')";`, false},
		{"hex escapes are not identifier escapes", `requ\x69re('bun:test');`, false},
		{"escaped keyword is not a dynamic import", `\u0069mport('bun:test');`, false},
		{"escaped require ignores extra argument", `requ\u0069re('bun:test',{});`, true},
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
		{"JSX parenthesized direct require", `const view=<code>{(require)('bun:test')}</code>;`, ".tsx", true},
		{"JSX parenthesized member excluded", `const view=<code>{(loader.require)('bun:test')}</code>;`, ".tsx", false},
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
		{"TS instantiation before division", `function value<T>(){} const ratio=value<number>/2;const {test}=require('bun:test');test('native',()=>{});`, ".ts", true},
		{"TS nested instantiation before division", `function value<T>(){} const ratio=value<Map<string,number>>/2;require('bun:test');`, ".ts", true},
		{"TS instantiation in template before division", "function value<T>(){}const text=`${value<number>/2}`;require('bun:test');", ".ts", true},
		{"TS instantiation ends before regexp operand", `function value<T>(){}const result=value<number> && /require('bun:test')/.test('');`, ".ts", false},
		{"TS comparison still permits regexp operand", `const result=left < middle + offset > /require('bun:test')/.test('');`, ".ts", false},
		{"TS generic as assertion before division", `type Id<T>=T;const ratio=8 as Id<number> /2;const {test}=require("bun:test");test("native",()=>{});`, ".ts", true},
		{"TS nested generic assertion before division", `type Id<T>=T;const ratio=8 as Id<Id<number>> /2;require("bun:test");`, ".ts", true},
		{"TS satisfies generic before division", `type Id<T>=T;const ratio=8 satisfies Id<number> /2;require("bun:test");`, ".ts", true},
		{"TS intersection assertion before division", `type Id<T>=T;const ratio=8 as Id<number> & Id<number> /2;const {test}=require('bun:test');test('native',()=>{});`, ".ts", true},
		{"TS union assertion before division", `type Id<T>=T;const ratio=8 as Id<number> | Id<number> /2;require('bun:test');`, ".ts", true},
		{"TS satisfies intersection before division", `type Id<T>=T;const ratio=8 satisfies Id<number> & Id<number> /2;require('bun:test');`, ".ts", true},
		{"TS assertion ends before runtime regexp operand", `type Id<T>=T;const value=8 as Id<number> && /require('bun:test')/.test('');`, ".ts", false},
		{"TS interface before regexp", `interface X {} /require("bun:test")/.test("");`, ".ts", false},
		{"TS enum before regexp", `enum X{A} /require("bun:test")/.test("");`, ".ts", false},
		{"TS ASI interface before regexp", "const n=1\ninterface X {}\n/require('bun:test')/.test('');", ".ts", false},
		{"TS nested enum before regexp", `function check(){enum X{A} /require("bun:test")/.test("");}`, ".ts", false},
		{"TS interface regexp then real require", `interface X {} /require("vitest")/.test("");require("bun:test");`, ".ts", true},
		{"TS constrained interface before regexp", `interface X<T extends {}> {} /require("bun:test")/.test("");`, ".ts", false},
		{"TS nested constrained interface before regexp", `interface X<T extends {value: {nested: number}}> {} /require("bun:test")/.test("");`, ".ts", false},
		{"TS generic superclass before regexp", `function make<T>(){return class{}}class Example extends make<{}>() {} /require("bun:test")/.test("");`, ".ts", false},
		{"TS generic class expression before division", `function make<T>(){return class{}}const ratio=class extends make<{}>() {} /2;require('bun:test');`, ".ts", true},
		{"TS constrained function before regexp", `function f<T extends {}>(){} /require("bun:test")/.test("");`, ".ts", false},
		{"TS void return declaration before regexp", `function helper():void {} /require('bun:test')/.test('');`, ".ts", false},
		{"TS void return expression before division", `const ratio=function():void {} /2;require('bun:test');`, ".ts", true},
		{"TS typed class method body", `class Example{method():number {if(true){} /require('bun:test')/.test('');return 0;}}`, ".ts", false},
		{"TS typed object method body", `const holder={method():number {if(true){} /require('bun:test')/.test('');return 0;}};`, ".ts", false},
		{"TS generic typed method body", `class Example{method<T>():T {if(true){} /require('bun:test')/.test('');return null!;}}`, ".ts", false},
		{"TS typed method retains real import", `const holder={method():number {if(true){} /require('vitest')/.test('');require('bun:test');return 0;}};`, ".ts", true},
		{"TS class field ASI before typed method", "class X { value=0\n method():void {require('bun:test').test('native',()=>{});} } new X().method();", ".ts", true},
		{"TS commented class field ASI before typed method", "class X { value=0/*\n*/method():void {require('bun:test');} }", ".ts", true},
		{"TS object-valued class field ASI before typed method", "class X { value={nested:0}\n method():void {require('bun:test');} }", ".ts", true},
		{"TS class field ASI restores statement body", "class X { value=0\n method():void {if(true){} /require('bun:test')/.test('');} }", ".ts", false},
		{"TS class field multiline operand remains executable", "class X { value=0+\n require('bun:test').test('native',()=>{}); }", ".ts", true},
		{"TS class field multiline member remains initializer", "class X { value=({method:()=>8}).\n method()\n /2; }require('bun:test');", ".ts", true},
		{"TS class field multiline call remains initializer", "class X { value=(()=>8)\n ()\n /2; }require('bun:test');", ".ts", true},
		{"TS class field multiline computed access remains initializer", "class X { value=[8]\n [0]\n /2; }require('bun:test');", ".ts", true},
		{"TS class field multiline comparison regexp", "class X { value=0\n instanceof /require('bun:test')/.constructor; }", ".ts", false},
		{"TS class field multiline assertion remains initializer", "class X { value=8\n as number\n /2; }require('bun:test');", ".ts", true},
		{"TS literal-named object method", `const x={"method"():void {require('bun:test').test('native',()=>{});}};x.method();`, ".ts", true},
		{"TS numeric-named object method", `const x={0():void {require('bun:test').test('native',()=>{});}};x[0]();`, ".ts", true},
		{"TS literal-named class method", `class X{"method"():void {require('bun:test');}}`, ".ts", true},
		{"TS numeric-named class method", `class X{0():void {require('bun:test');}}`, ".ts", true},
		{"TS literal-named method after field ASI", "class X{value=0\n 'method'():void {require('bun:test');}}", ".ts", true},
		{"TS numeric-named method after field ASI", "class X{value=0\n 0():void {require('bun:test');}}", ".ts", true},
		{"TS computed typed object method", `const x={["method"]():void {require('bun:test');}};`, ".ts", true},
		{"TS computed typed class method", `class X{["method"]():void {require('bun:test');}}`, ".ts", true},
		{"TS generic literal-named object method", `const x={"method"<T>():T {require('bun:test');return null!;}};`, ".ts", true},
		{"TS literal-named method regexp stays opaque", `const x={"method"():void {if(true){} /require('bun:test')/.test('');}};`, ".ts", false},
		{"TS numeric-named method regexp stays opaque", `const x={0():void {if(true){} /require('bun:test')/.test('');}};`, ".ts", false},
		{"TS computed method regexp stays opaque", `const x={["method"]():void {if(true){} /require('bun:test')/.test('');}};`, ".ts", false},
		{"TS literal-named property executable value", `const x={"method":require('bun:test')};`, ".ts", true},
		{"TS numeric-named property executable value", `const x={0:require('bun:test')};`, ".ts", true},
		{"TS computed key remains executable", `const x={[require('bun:test')]:0};`, ".ts", true},
		{"TS typed method object keeps division", `const ratio={method():number{return 8;}}/2;require('bun:test');`, ".ts", true},
		{"TS abstract class before regexp", `abstract class Example {} /require('bun:test')/.test('');`, ".ts", false},
		{"TS declare class before regexp", `declare class Example {} /require('bun:test')/.test('');`, ".ts", false},
		{"TS exported abstract class before regexp", `export abstract class Example {} /require('bun:test')/.test('');`, ".ts", false},
		{"TS modifiers after ASI preserve declaration", "const value=0\nabstract class Example {}\n/require('bun:test')/.test('');", ".ts", false},
		{"TS decorated class declaration before regexp", `function decorate<T>(value:T){return value;} @decorate class Example {} /require('bun:test')/.test('');`, ".ts", false},
		{"TS multiple class decorators before regexp", `@first @second({nested:()=>({value:0})}) class Example {} /require('bun:test')/.test('');`, ".ts", false},
		{"TS class decorator regexp argument stays opaque", `@decorate(/require('bun:test')/.source) class Example {} /require('bun:test')/.test('');`, ".ts", false},
		{"TS class decorator argument retains native call", `@decorate(require('bun:test')) class Example {}`, ".ts", true},
		{"TS decorated class after ASI", "const n=0\n@decorate class Example {}\n/require('bun:test')/.test('');", ".ts", false},
		{"TS exported decorated class before regexp", `export @decorate class Example {} /require('bun:test')/.test('');`, ".ts", false},
		{"TS decorated class expression keeps division", `const ratio=@decorate class Example {} /2;require('bun:test');`, ".ts", true},
		{"TS multiple decorated class expression keeps division", `const ratio=@first @second({value:0}) class {} /2;require('bun:test');`, ".ts", true},
		{"TS grouped decorated class expression keeps division", `const ratio=(@decorate class {})/2;require('bun:test');`, ".ts", true},
		{"TS returned decorated class expression keeps division", `function f(){return @decorate class {} /2;}require('bun:test');`, ".ts", true},
		{"TS decorated class expression in decorator argument", `@decorate(@other class {}) class Example {} /require('bun:test')/.test('');`, ".ts", false},
		{"TS abstract contextual identifier keeps division", "const abstract=8;abstract\n/2;require('bun:test');", ".ts", true},
		{"TS declare contextual identifier keeps division", "const declare=8;declare\n/2;require('bun:test');", ".ts", true},
		{"TS ambient signature ASI before statement", "declare function example():number\nif(true){} /require('bun:test')/.test('');", ".ts", false},
		{"TS ambient void signature ASI before statement", "declare function example():void\nif(true){} /require('bun:test')/.test('');", ".ts", false},
		{"TS ambient signature ASI before regexp", "declare function example():number\n/require('bun:test')/.test('');", ".ts", false},
		{"TS ambient signature preserves later evidence", "declare function example():number\nif(true){} /require('vitest')/.test('');require('bun:test');", ".ts", true},
		{"TS return type query continues across newline", "declare const value:object;function example():typeof\nvalue {return value;} /require('bun:test')/.test('');", ".ts", false},
		{"TS function returning callable before regexp", `function f(): () => number { return () => 0; } /require("bun:test")/.test("");`, ".ts", false},
		{"TS function returning object before regexp", `function f(): {value:number} {return {value:0};} /require("bun:test")/.test("");`, ".ts", false},
		{"TS function returning callable object before regexp", `function f(): () => {value:number} {return () => ({value:0});} /require("bun:test")/.test("");`, ".ts", false},
		{"TS typed function expression before division", `const ratio=function(): () => number {return () => 0;} /2;require('bun:test');`, ".ts", true},
		{"TS type alias ASI before regexp", "type X = {}\n/require('bun:test')/.test('');", ".ts", false},
		{"TS primitive type alias ASI before regexp", "type X = number\n/require('bun:test')/.test('');", ".ts", false},
		{"TS nested type alias ASI before regexp", "type X = {value:{nested:number}}\n/require('bun:test')/.test('');", ".ts", false},
		{"TS callable type alias ASI before regexp", "type X = () => {value:number}\n/require('bun:test')/.test('');", ".ts", false},
		{"TS generic type alias ASI before regexp", "type X<T> = {value:T}\n/require('bun:test')/.test('');", ".ts", false},
		{"TS type alias ASI preserves real evidence", "type X = {}\n/require('vitest')/.test('');require('bun:test');", ".ts", true},
		{"TS alias ends before runtime assignment division", "let x=0;type X = {}\nx=8\n/2;const {test}=require('bun:test');test('native',()=>{});", ".ts", true},
		{"TS generic alias ends before runtime call division", "type Id<T>=T;type X=Id<number>\nMath.abs(8)\n/2;require('bun:test');", ".ts", true},
		{"TS alias qualified multiline type before regexp", "namespace N{export type Value={};}type X=N.\nValue\n/require('bun:test')/.test('');", ".ts", false},
		{"TS alias multiline type query before regexp", "const value=8;type X=typeof\nvalue\n/require('bun:test')/.test('');", ".ts", false},
		{"TS alias multiline conditional type before regexp", "type X<T>=T\nextends\n{}\n?number\n:string\n/require('bun:test')/.test('');", ".ts", false},
		{"TS alias multiline readonly type before regexp", "type X=readonly\nnumber[]\n/require('bun:test')/.test('');", ".ts", false},
		{"TS uninitialized variable type ASI", "let value: number\n/require('bun:test')/.test('');", ".ts", false},
		{"TS uninitialized generic variable type ASI", "let value: Record<string,number>\n/require('bun:test')/.test('');", ".ts", false},
		{"TS uninitialized array variable type ASI", "let value: number[]\n/require('bun:test')/.test('');", ".ts", false},
		{"TS uninitialized void variable type ASI", "let value: void\n/require('bun:test')/.test('');", ".ts", false},
		{"TS uninitialized type ASI before assignment division", "let value:number\nvalue=8\n/2;require('bun:test');", ".ts", true},
		{"TS uninitialized type ASI before call division", "let value:number\nMath.abs(8)\n/2;require('bun:test');", ".ts", true},
		{"TS initialized type keeps multiline division", "let value:number=8\n/2;require('bun:test');", ".ts", true},
		{"TS label is not a variable annotation", "let value=8;label:value\n/2;require('bun:test');", ".ts", true},
		{"TS let contextual label is not a declaration", "const value=8;let:value\n/2;require('bun:test');", ".ts", true},
		{"JS let contextual label is not a declaration", "const value=8;let:value\n/2;require('bun:test');", ".cjs", true},
		{"TS variable annotation query continuation", "let source=8;let value:typeof\nsource\n/require('bun:test')/.test('');", ".ts", false},
		{"TS annotation ASI before label block", "let value:number\nlabel:{} /require('bun:test')/.test('');", ".ts", false},
		{"TS type identifier keeps multiline division", "const type=8;const ratio=type\n/2;require('bun:test');", ".ts", true},
		{"TS contextual type statement keeps division", "let type=8;type\n/2;require('bun:test');", ".ts", true},
		{"TS type property keeps multiline division", "const ratio=({type:8}).type\n/2;require('bun:test');", ".ts", true},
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
		{"optional require ignores extra argument", `require?.("bun:test",{});`, ".cjs", true},
		{"generic bare require", `const {test}=require<{test:(name:string,cb:()=>void)=>void}>("bun:test");test("native",()=>{});`, ".ts", true},
		{"generic require nested parameter default", `const {test}=require<{test:<T = unknown>(name:string,cb:()=>T)=>void}>('bun:test');test('native',()=>{});`, ".ts", true},
		{"generic require mapped readonly addition", `const {test}=require<{+readonly [P in 'test']:(name:string,cb:()=>void)=>void}>('bun:test');test('native',()=>{});`, ".ts", true},
		{"generic require mapped optional addition", `const {test}=require<{[P in 'test']+?:(name:string,cb:()=>void)=>void}>('bun:test');test?.('native',()=>{});`, ".ts", true},
		{"generic require nested default ignores extra argument", `require<{test:<T = unknown>(name:string,cb:()=>T)=>void}>('bun:test',{});`, ".ts", true},
		{"private generic require", `class Example{#require<T>(value:string){return value;}load(){return this.#require<unknown>('bun:test');}}`, ".ts", false},
		{"optional generic require", `require?.<Record<string,unknown>>("bun:test");`, ".ts", true},
		{"generic require with optional postfix", `require<unknown>?.('bun:test');`, ".ts", true},
		{"non-null bare require", `require!('bun:test');`, ".ts", true},
		{"non-null generic require", `require!<unknown>('bun:test');`, ".ts", true},
		{"parenthesized non-null generic require", `(require!)<unknown>('bun:test');`, ".ts", true},
		{"TS as-asserted bare require callee", `const {test}=(require as typeof require)('bun:test');test('native',()=>{});`, ".ts", true},
		{"TS satisfies bare require callee", `const {test}=(require satisfies Function)('bun:test');test('native',()=>{});`, ".ts", true},
		{"TS prefix-asserted bare require callee", `const {test}=(<typeof require>require)('bun:test');test('native',()=>{});`, ".ts", true},
		{"TSX as-asserted bare require callee", `(require as typeof require)('bun:test');`, ".tsx", true},
		{"MTS prefix-asserted bare require callee", `(<typeof require>require)('bun:test');`, ".mts", true},
		{"TSX JSX text is not an asserted callee", `const view=<Code>require as typeof require</Code>;`, ".tsx", false},
		{"TS nested erased bare require callee", `((require as typeof require) satisfies Function)('bun:test');`, ".ts", true},
		{"TS asserted optional require callee", `(require as typeof require)?.('bun:test');`, ".ts", true},
		{"TS asserted non-null require callee", `(require! as typeof require)('bun:test');`, ".ts", true},
		{"TS asserted generic require callee", `(require as typeof require)<unknown>('bun:test');`, ".ts", true},
		{"TS intersection asserted require callee", `(require as Function & {name:string})('bun:test');`, ".ts", true},
		{"TS asserted callable nested default", `(require as {<T = unknown>(name:string):T})('bun:test');`, ".ts", true},
		{"TS asserted grouped type query", `(require as (typeof require))('bun:test');`, ".ts", true},
		{"TS grouped prefix asserted require callee", `(<typeof require>(require))('bun:test');`, ".ts", true},
		{"TS asserted require ignores extra argument", `(require as typeof require)('bun:test',{});`, ".ts", true},
		{"TS satisfies require ignores extra argument", `(require satisfies Function)('bun:test',{});`, ".ts", true},
		{"TS prefix assertion ignores extra argument", `(<typeof require>require)('bun:test',{});`, ".ts", true},
		{"TS asserted member is not bare require", `(loader.require as typeof require)('bun:test');`, ".ts", false},
		{"TS asserted sequence is not bare require", `(other, require as typeof require)('bun:test');`, ".ts", false},
		{"TS sequence after assertion is not bare require", `(require as typeof require, other)('bun:test');`, ".ts", false},
		{"TS asserted alias is not bare require", `(other as typeof require)('bun:test');`, ".ts", false},
		{"TS prefix asserted alias is not bare require", `(<typeof require>other)('bun:test');`, ".ts", false},
		{"TS asserted require argument is not callee", `f(require as typeof require)('bun:test');`, ".ts", false},
		{"TS asserted require condition is not callee", `if(require as typeof require)('bun:test');`, ".ts", false},
		{"TS prefix asserted require argument is not callee", `f(<typeof require>require)('bun:test');`, ".ts", false},
		{"TS asserted require property call is not direct", `(require as typeof require).call(null,'bun:test');`, ".ts", false},
		{"TS asserted require computed property is not direct", `(require as typeof require)['call'](null,'bun:test');`, ".ts", false},
		{"JS does not erase require assertions", `(require as Function)('bun:test');`, ".cjs", false},
		{"generic optional postfix ignores extra argument", `require<unknown>?.('bun:test',{});`, ".ts", true},
		{"non-null require ignores extra argument", `require!('bun:test',{});`, ".ts", true},
		{"non-null generic member is not bare require", `loader.require!<unknown>('bun:test');`, ".ts", false},
		{"non-null require is TS only", `require!('bun:test');`, ".cjs", false},
		{"escaped generic require", `requ\u0069re!<unknown>('bun:test');`, ".ts", true},
		{"generic require trailing comma", `require<Record<string,unknown>>("bun:test",);`, ".ts", true},
		{"generic require ignores extra argument", `require<Record<string,unknown>>("bun:test",{});`, ".ts", true},
		{"member generic require", `loader.require<Record<string,unknown>>("bun:test");`, ".ts", false},
		{"optional member require", `loader?.require("bun:test");`, ".cjs", false},
		{"optional member generic require", `loader?.require<Record<string,unknown>>("bun:test");`, ".ts", false},
		{"member optional require", `loader.require?.("bun:test");`, ".cjs", false},
		{"generic require other module", `require<Record<string,unknown>>("vitest");`, ".ts", false},
		{"generic require negative literal type", `require<-1>('bun:test');`, ".ts", true},
		{"generic require negative literal union", `require<-1 | -2>('bun:test');`, ".ts", true},
		{"generic require mapped readonly removal", `require<{-readonly [P in 'test']:(name:string,cb:()=>void)=>void}>('bun:test');`, ".ts", true},
		{"generic require mapped optional removal", `require<{[P in 'test']-?:(name:string,cb:()=>void)=>void}>('bun:test');`, ".ts", true},
		{"generic require intersection and nested defaults", `require<{test:<T = unknown>()=>T} & {name:string}>('bun:test');`, ".ts", true},
		{"require multiplication comparison is not instantiation", `const middle=1,factor=2,right=3;const value=(require < middle * factor, right > ('bun:test'));console.log(value);`, ".ts", false},
		{"require subtraction comparison is not instantiation", `const value=(require < middle - factor, right > ('bun:test'));`, ".ts", false},
		{"require unary runtime comparison is not instantiation", `const value=(require < -middle, right > ('bun:test'));`, ".ts", false},
		{"require xor comparison is not instantiation", `const value=(require < middle ^ factor, right > ('bun:test'));`, ".ts", false},
		{"require instanceof comparison is not instantiation", `const value=(require < middle instanceof Function, right > ('bun:test'));`, ".ts", false},
		{"require in comparison is not instantiation", `const value=(require < middle in object, right > ('bun:test'));`, ".ts", false},
		{"require delete comparison is not instantiation", `const value=(require < delete object.key, right > ('bun:test'));`, ".ts", false},
		{"require comparison with nested multiplication", `const value=(require < (middle * factor), right > ('bun:test'));`, ".ts", false},
		{"require multiplication comparison preserves later evidence", `const value=(require < middle * factor, right > ('vitest'));require('bun:test');`, ".ts", true},
		{"multiplication comparison regexp stays opaque", `const value=left < middle * factor > /require('bun:test')/.test('');`, ".ts", false},
		{"negative instantiation keeps division", `const ratio=value<-1>/2;require('bun:test');`, ".ts", true},
		{"generic require is TS only", `require<Record<string,unknown>>("bun:test");`, ".cjs", false},
		{"dynamic import empty options", `const tests = import("bun:test", {});`, ".ts", true},
		{"dynamic import options expression", `const tests = import("bun:test", makeOptions({label: ")", values: [1, 2]}));`, ".ts", true},
		{"dynamic import generic options", `function options<A,B>(){return {};}const {test}=await import('bun:test',options<number,string>());test('native',()=>{});`, ".ts", true},
		{"dynamic import nested generic options", `import('bun:test',options<Map<string,number>,Array<string>>());`, ".ts", true},
		{"dynamic import nested default type options", `import('bun:test',options<{value:<T = unknown>()=>T},number>());`, ".ts", true},
		{"dynamic import generic options trailing comma", `import('bun:test',options<number,string>(),);`, ".ts", true},
		{"dynamic import optional generic options", `import('bun:test',options?.<string,number>());`, ".ts", true},
		{"dynamic import non-null generic options", `import('bun:test',options!<string,number>());`, ".ts", true},
		{"dynamic import instantiation satisfies options", `import('bun:test',options<string,number> satisfies unknown);`, ".ts", true},
		{"dynamic import instantiation instanceof options", `function options<A,B>(){return {}};const {test}=await import('bun:test',options<string,number> instanceof Function ? {} : {});test('native',()=>{});`, ".ts", true},
		{"dynamic import instantiation xor options", `function options<A,B>(){return {}};const {test}=await import('bun:test',options<string,number> ^ 0);test('native',()=>{});`, ".ts", true},
		{"dynamic import instantiation tagged template options", "function options<A,B>(){return {}};const {test}=await import('bun:test',options<string,number>`value`);test('native',()=>{});", ".ts", true},
		{"dynamic import generic tagged template interpolation", "import('bun:test',options<string,number>`${1,2}`);", ".ts", true},
		{"dynamic import instantiation instanceof extra argument", `import('bun:test',options<string,number> instanceof Function ? {} : {},{});`, ".ts", false},
		{"dynamic import instantiation xor extra argument", `import('bun:test',options<string,number> ^ 0,{});`, ".ts", false},
		{"dynamic import instantiation tagged template extra argument", "import('bun:test',options<string,number>`value`,{});", ".ts", false},
		{"dynamic import generic tagged interpolation extra argument", "import('bun:test',options<string,number>`${1,2}`,{});", ".ts", false},
		{"dynamic import multiplication comparison keeps comma", `import('bun:test',left < middle * factor,right > (last));`, ".ts", false},
		{"dynamic import subtraction comparison keeps comma", `import('bun:test',left < middle - factor,right > (last));`, ".ts", false},
		{"dynamic import optional generic options extra argument", `import('bun:test',options?.<string,number>(),{});`, ".ts", false},
		{"dynamic import non-null generic options extra argument", `import('bun:test',options!<string,number>(),{});`, ".ts", false},
		{"dynamic import instantiation satisfies extra argument", `import('bun:test',options<string,number> satisfies unknown,{});`, ".ts", false},
		{"dynamic import leading assertion options", `const {test}=await import("bun:test",<Record<string,unknown>>{});test("native",()=>{});`, ".ts", true},
		{"dynamic import nested assertion options", `import("bun:test",<Record<string,Record<string,unknown>>>{});`, ".ts", true},
		{"dynamic import consecutive assertions", `import("bun:test",<Record<string,unknown>><Record<string,unknown>>{});`, ".ts", true},
		{"dynamic import nested expression assertion", `import("bun:test",makeOptions(<Record<string,unknown>>{}));`, ".ts", true},
		{"dynamic import conditional assertion", `import("bun:test",ready?<Record<string,unknown>>{}:{});`, ".ts", true},
		{"dynamic import unary assertion options", `import('bun:test',void <Record<string,unknown>>{});`, ".ts", true},
		{"dynamic import binary assertion options", `import('bun:test',false || <Record<string,unknown>>{});`, ".ts", true},
		{"dynamic import negated assertion options", `import('bun:test',!<Record<string,unknown>>{});`, ".ts", true},
		{"dynamic import unary assertion extra argument", `import('bun:test',void <Record<string,unknown>>{},{});`, ".ts", false},
		{"dynamic import binary assertion extra argument", `import('bun:test',false || <Record<string,unknown>>{},{});`, ".ts", false},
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
		{"dynamic import addition comparison keeps comma", `import('bun:test',left < middle + offset,right > (last));`, ".ts", false},
		{"dynamic import assignment comparison keeps comma", `import('bun:test',left < (middle = offset),right > (last));`, ".ts", false},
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
		{"require ignores import-like options", `const tests = require("bun:test", {});`, ".ts", true},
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

func TestDetectBunModuleEvidenceContexts(t *testing.T) {
	cases := []struct {
		name   string
		source string
		ext    string
		want   bool
	}{
		{"require additional arguments", `const {test}=require('bun:test',{},1);test('native',()=>{});`, ".cjs", true},
		{"require spread argument", `require('bun:test',...[]);`, ".cjs", true},
		{"require spread after options", `require('bun:test',{},...[]);`, ".ts", true},
		{"require nested argument commas", `require('bun:test',()=>({values:[1,2]}),3);`, ".ts", true},
		{"require missing argument", `require('bun:test',,{});`, ".cjs", false},
		{"hashbang arguments are opaque", "#!/bin/x require('bun:test')\nconsole.log('ordinary');", ".cjs", false},
		{"hashbang ends before executable import", "#!/bin/x require('vitest')\nrequire('bun:test');", ".cjs", true},
		{"hashbang CR terminator", "#!/bin/x require('bun:test')\rconsole.log('ordinary');", ".cjs", false},
		{"integer member dot", `Number.prototype.require=s=>s;0.. require('bun:test');`, ".cjs", false},
		{"commented numeric member dot", `0../* method */require('bun:test');`, ".cjs", false},
		{"fraction member dot", `0.5. require('bun:test');`, ".cjs", false},
		{"leading fraction member dot", `.5. require('bun:test');`, ".cjs", false},
		{"exponent member dot", `1e+2. require('bun:test');`, ".cjs", false},
		{"radix member dot", `0xff. require('bun:test');`, ".cjs", false},
		{"bigint member dot", `1n. require('bun:test');`, ".cjs", false},
		{"numeric division preserves import", `const n=1.5e-2/2;require('bun:test');`, ".cjs", true},
		{"JSX opening delimiter whitespace", `const view=< code>require('bun:test')</code>;`, ".tsx", false},
		{"JSX closing delimiter whitespace", `const view=<code>require('bun:test')</ code>;`, ".tsx", false},
		{"JSX delimiter comments", `const view=< /* open */ code>require('bun:test')</ /* close */ code>;`, ".tsx", false},
		{"JSX fragment delimiter whitespace", `const view=< >require('bun:test')</ >;`, ".tsx", false},
		{"JSX delimiter trivia retains expression", `const view=< /* open */ code>{require('bun:test')}</ /* close */ code>;`, ".tsx", true},
		{"JS loader delimiter trivia", `const view=< code>require('bun:test')</ code>;`, ".js", false},
		{"private typed method executable body", `class X{#load():void {require('bun:test');}load(){this.#load();}}new X().load();`, ".ts", true},
		{"private typed method regexp body", `class X{#load():void {if(true){} /require('bun:test')/.test('');}}`, ".ts", false},
		{"private method after field ASI", "class X{value=0\n#load():void {require('bun:test');}}", ".ts", true},
		{"private method named require is not a call", `class X{#require():void {}}`, ".ts", false},
		{"function typed field ASI", "class X{callback:()=>void\nload():void {require('bun:test');}}", ".ts", true},
		{"function typed field ASI regexp", "class X{callback:()=>void\nload():void {if(true){} /require('bun:test')/.test('');}}", ".ts", false},
		{"generic function typed field ASI", "class X{callback:<T>()=>T\nload():void {require('bun:test');}}", ".ts", true},
		{"field type query newline continuation", "class X{callback:typeof\nrequire\nload():void {require('bun:test');}}", ".ts", true},
		{"computed method after field annotation", "class X{value:number\n['load']():void {require('bun:test');}}", ".ts", true},
		{"computed method after function field annotation", "class X{value:()=>void\n['load']():void {require('bun:test');}}", ".ts", true},
		{"computed method after annotation regexp", "class X{value:number\n['load']():void {if(true){} /require('bun:test')/.test('');}}", ".ts", false},
		{"computed initializer access continues field", "class X{value=[8]\n[0]\n/2;}require('bun:test');", ".ts", true},
		{"initialized multi-binding annotation ASI", "let a=1,b:number\n/require('bun:test')/.test('');", ".ts", false},
		{"nested initializer multi-binding annotation ASI", "let a=({value:[1,2]}),b:()=>void\n/require('bun:test')/.test('');", ".ts", false},
		{"nested declaration preserves outer binding list", "let a=(()=>{const inner=1;return inner;})(),b:number\n/require('bun:test')/.test('');", ".ts", false},
		{"initialized multi-binding division", "let a=1,b:number=8\n/2;require('bun:test');", ".ts", true},
		{"optional method cannot poison later label", `class X{method?(){}} {label:{} /require('bun:test')/.test('');}`, ".ts", false},
		{"optional field cannot poison later label", `class X{value?:number} {label:{} /require('bun:test')/.test('');}`, ".ts", false},
		{"optional parameter cannot poison later scope", `function f(value?:number){} {label:{} /require('bun:test')/.test('');}`, ".ts", false},
		{"conditional field retains expression context", `class X{value=false?0:{valueOf:()=>8}/2;}require('bun:test');`, ".ts", true},
		{"of identifier division", `const of=8;const ratio=of/2;require('bun:test');`, ".cjs", true},
		{"yield identifier division", `const yield=8;const ratio=yield/2;require('bun:test');`, ".cjs", true},
		{"of loop regexp operand", `for(const value of /require('bun:test')/.source){}`, ".cjs", false},
		{"of loop binding identifier", `for(const of of [8]){const ratio=of/2;require('bun:test');}`, ".cjs", true},
		{"generator yield regexp operand", `function* f(){yield /require('bun:test')/;}`, ".cjs", false},
		{"generator method yield regexp operand", `const x={*f(){yield /require('bun:test')/;}};`, ".cjs", false},
		{"nested nongenerator yield identifier", `function* f(){function inner(){const yield=8;yield/2;require('bun:test');}}`, ".cjs", true},
		{"extends regexp operand", `class X extends /require('bun:test')/.constructor {}`, ".cjs", false},
		{"extends executable operand", `class X extends require('bun:test').constructor {}`, ".cjs", true},
		{"conditional assertion callee", `(require as any extends any ? typeof require : never)('bun:test');`, ".ts", true},
		{"conditional satisfies callee", `(require satisfies any extends any ? typeof require : never)('bun:test');`, ".ts", true},
		{"chained conditional assertion callee", `(require as any extends any ? typeof require : never as Function)('bun:test');`, ".ts", true},
		{"nested conditional assertion callee", `(require as any extends any ? any extends any ? typeof require : never : never)('bun:test');`, ".ts", true},
		{"runtime conditional is not transparent callee", `(require as any ? require : other)('bun:test');`, ".ts", false},
		{"conditional asserted alias is not require", `(other as any extends any ? typeof require : never)('bun:test');`, ".ts", false},
		{"defaulted generic function assertion", `(require as <T=any>(name:string)=>T)('bun:test');`, ".ts", true},
		{"defaulted generic function satisfies", `(require satisfies <T=any>(name:string)=>T)('bun:test');`, ".ts", true},
		{"defaulted generic function assertion alias", `(other as <T=any>(name:string)=>T)('bun:test');`, ".ts", false},
		{"void expression is not type argument", `const value=(require < void 0,1 > ('bun:test'));`, ".ts", false},
		{"await expression is not type argument", `const value=(require < await Promise.resolve(1),1 > ('bun:test'));`, ".ts", false},
		{"constructor expression is not type argument", `const value=(require < new Number(1),1 > ('bun:test'));`, ".ts", false},
		{"typeof literal is not type argument", `const value=(require < typeof 0,1 > ('bun:test'));`, ".ts", false},
		{"void type argument remains valid", `require<void>('bun:test');`, ".ts", true},
		{"typeof type argument remains valid", `require<typeof require>('bun:test');`, ".ts", true},
		{"constructor type argument remains valid", `require<new (name:string)=>object>('bun:test');`, ".ts", true},
		{"less equal instantiation continuation", `import('bun:test',options<string,number> <= options ? {} : {});`, ".ts", true},
		{"left shift instantiation continuation", `import('bun:test',options<string,number> << 0);`, ".ts", true},
		{"less equal instantiation extra import argument", `import('bun:test',options<string,number> <= options ? {} : {},{});`, ".ts", false},
		{"left shift instantiation extra import argument", `import('bun:test',options<string,number> << 0,{});`, ".ts", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json":       `{"scripts":{"test":"vitest"}}`,
				"case.test" + tc.ext: tc.source,
			})
			if _, got := New().Detect(root); got != tc.want {
				t.Fatalf("Detect = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestDetectBunErasedMemberBoundaries(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   bool
	}{
		{"function runtime call after assertion", "function register(){const n=1 as number;console.log(n)\nrequire('bun:test')\n.test('native',()=>{})}register();", true},
		{"block runtime call after assertion", "{const n=1 as number;console.log(n)\nrequire('bun:test')\n.test('native',()=>{})}", true},
		{"arrow runtime call after assertion", "const register=()=>{const n=1 as number;console.log(n)\nrequire('bun:test')\n.test('native',()=>{})};register();", true},
		{"method runtime call after assertion", "class X{register(){const n=1 as number;console.log(n)\nrequire('bun:test')\n.test('native',()=>{})}}new X().register();", true},
		{"runtime call after closed asserted type", "function register(){const value={} as {value?:number};console.log(value)\nrequire('bun:test')\n.test('native',()=>{})}register();", true},
		{"runtime call after generic instantiation", "function identity<T>(value:T){return value;}function register(){identity<number>(1)\nrequire('bun:test')\n.test('native',()=>{})}register();", true},
		{"runtime call after contextual generic callee", "function register(){const await=<T>(value:T)=>value;await<number>(1)\nrequire('bun:test')\n.test('native',()=>{})}register();", true},
		{"runtime call in parameter default", "function register(value:unknown=(()=>{const n=1 as number;console.log(n)\nrequire('bun:test')\n.test('native',()=>{})})()){}register();", true},
		{"runtime call in decorator argument", "function decorate(value:unknown){return ()=>{}}@decorate((()=>{const n=1 as number;console.log(n)\nrequire('bun:test')\n.test('native',()=>{});return null})())class X{}", true},
		{"asserted call keeps newline members", "(require as {value:number\n(name:'bun:test'):unknown})('bun:test');", true},
		{"nested generic type keeps newline members", "require<[{value:Promise<void>\nload()}]>('bun:test');", true},
		{"mapped assertion remains erased", "(require as {[K in 'test']:(name:string,cb:()=>void)=>void})('bun:test');", true},
		{"type query and following member remain erased", "const value=0 as {value:typeof require\nrequire(name:'bun:test'):unknown};", false},
		{"type members do not supply runtime evidence", "const value=0 as {value:number\nrequire(name:'bun:test'):unknown};", false},
		{"runtime regexp after assertion stays opaque", "function register(){const n=1 as number;console.log(n);\n/require('bun:test')/.test('')}register();", false},
		{"default interface before regexp", `export default interface X {} /require("bun:test")/.test("");`, false},
		{"commented default interface before regexp", "export/*export*/default/*default*/interface/*name*/X{}/*body*/ /require('bun:test')/.test('');", false},
		{"generic default interface before regexp", `export default interface X<T extends {value:number}> {} /require("bun:test")/.test("");`, false},
		{"extended default interface before regexp", `interface Base<T>{}export default interface X<T> extends Base<T> {} /require("bun:test")/.test("");`, false},
		{"default interface preserves following runtime call", "export default interface X{} /require('ordinary')/.test('');require('bun:test').test('native',()=>{});", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json": `{"scripts":{"test":"vitest"}}`,
				"case.test.ts": tc.source,
			})
			if _, got := New().Detect(root); got != tc.want {
				t.Fatalf("Detect = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestDetectBunLongComparisonOptions(t *testing.T) {
	comparisons := "a" + strings.Repeat("<a", 10000)
	assertions := "require" + strings.Repeat(" as typeof require", 10000)
	for _, tc := range []struct {
		name   string
		source string
		want   bool
	}{
		{"single options argument", `let a=0;function unused(){return import("bun:test",` + comparisons + `);}`, true},
		{"comparison keeps extra comma boundary", `let a=0;function unused(){return import("bun:test",` + comparisons + `,{});}`, false},
		{"comparison before real evidence", `let a=0;function unused(){return import("vitest",` + comparisons + `);}require("bun:test");`, true},
		{"long erased assertion callee", `const value=(` + assertions + `)('bun:test');`, true},
		{"long assertion argument is not direct callee", `f(` + assertions + `)('bun:test');`, false},
		{"long erased module argument", `require('bun:test'` + strings.Repeat(" as string", 10000) + `);`, true},
		{"long erased module argument preserves runtime suffix", `require('bun:test'` + strings.Repeat(" as string", 10000) + `+'other');`, false},
		{"long template type assertion chain", "require('bun:test'" + strings.Repeat(" as `bun:${string}`", 10000) + ");", true},
		{"long template type chain keeps runtime suffix", "require('bun:test'" + strings.Repeat(" as `bun:${string}`", 10000) + "+'other');", false},
		{"long union of template types", "require('bun:test' as " + strings.Repeat("`bun:${string}` | ", 10000) + "`bun:test`);", true},
		{"deep erased module groups", `require(` + strings.Repeat("(", 10000) + `'bun:test'` + strings.Repeat(" as string)", 10000) + `);`, true},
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

func TestDetectBunContextualTypesAndJSXTrivia(t *testing.T) {
	cases := []struct {
		name   string
		source string
		ext    string
		want   bool
	}{
		{"void identifier comparison", `const x=1;const value=(require < void x, 1 > ('bun:test'));`, ".ts", false},
		{"void boolean comparison", `const value=(require < void true, 1 > ('bun:test'));`, ".ts", false},
		{"void grouped comparison", `const value=(require < void (x), 1 > ('bun:test'));`, ".ts", false},
		{"typeof call comparison", `function x(){return 1;}const value=(require < typeof x(), 1 > ('bun:test'));`, ".ts", false},
		{"contextual await type", `type await=unknown;const {test}=require<await>('bun:test');test('native',()=>{});`, ".ts", true},
		{"contextual await union type", `type await=unknown;require<await | void>('bun:test');`, ".ts", true},
		{"await expression comparison", `const value=(require < await x, 1 > ('bun:test'));`, ".ts", false},
		{"runtime call comparison", `function x(){return 1;}const value=(require < x(), 1 > ('bun:test'));`, ".ts", false},
		{"runtime member call comparison", `const value=(require < Math.random(), 1 > ('bun:test'));`, ".ts", false},
		{"runtime parenthesized conditional comparison", `const value=(require < (true ? 1 : 0), 1 > ('bun:test'));`, ".ts", false},
		{"runtime conditional comparison", `const value=(require < true ? 1 : 0, 1 > ('bun:test'));`, ".ts", false},
		{"runtime shift comparison", `const value=(require << x, 1 > ('bun:test'));`, ".ts", false},
		{"runtime call comparison preserves later evidence", `const value=(require < x(), 1 > ('vitest'));require('bun:test');`, ".ts", true},
		{"type function parameters", `require<(x:string)=>void>('bun:test');`, ".ts", true},
		{"type callable member", `require<{load(x?:string):void}>('bun:test');`, ".ts", true},
		{"type generic function", `require<<T>()=>T>('bun:test');`, ".ts", true},
		{"type grouped generic function", `require<(<T>()=>T)>('bun:test');`, ".ts", true},
		{"type constructor", `require<abstract new ()=>void>('bun:test');`, ".ts", true},
		{"type grouped keyof", `require<keyof (NativeTests)>('bun:test');`, ".ts", true},
		{"type grouped readonly", `require<readonly (NativeTests)[]>('bun:test');`, ".ts", true},
		{"type conditional", `require<T extends (U) ? void : never>('bun:test');`, ".ts", true},
		{"type import", `require<import('native-types')>('bun:test');`, ".ts", true},
		{"type import query", `require<typeof import('native-types')>('bun:test');`, ".ts", true},
		{"nonasync await parameter division", `function f(await){const ratio=await/2;require('bun:test').test('native',()=>{});}f(8);`, ".ts", true},
		{"nonasync await local division", `function f(){const await=8;const ratio=await/2;require('bun:test');}`, ".ts", true},
		{"nonasync function inside async", `async function outer(){function f(await){const ratio=await/2;require('bun:test');}}`, ".ts", true},
		{"nonasync method await division", `const obj={f(await){const ratio=await/2;require('bun:test');}};`, ".ts", true},
		{"nonasync arrow await division", `const f=(await)=>{const ratio=await/2;require('bun:test');};`, ".ts", true},
		{"nonasync concise arrow await division", `const f=(await)=>await/2;require('bun:test');`, ".ts", true},
		{"top level await regexp", `await /require('bun:test')/.test('');`, ".ts", false},
		{"async function await regexp", `async function f(){await /require('bun:test')/.test('');}`, ".ts", false},
		{"async method await regexp", `const obj={async f(){await /require('bun:test')/.test('');}};`, ".ts", false},
		{"async generator method await regexp", `const obj={async *f(){await /require('bun:test')/.test('');}};`, ".ts", false},
		{"async block arrow await regexp", `const f=async()=>{await /require('bun:test')/.test('');};`, ".ts", false},
		{"async concise arrow await regexp", `function f(){return async()=>await /require('bun:test')/.test('');}`, ".ts", false},
		{"void as assertion division", `const ratio=8 as void /2;require('bun:test').test('native',()=>{});`, ".ts", true},
		{"void satisfies assertion division", `undefined satisfies void /2;require('bun:test').test('native',()=>{});`, ".ts", true},
		{"void union assertion division", `const ratio=8 as unknown | void /2;require('bun:test');`, ".ts", true},
		{"assertion ends before runtime unary", `const value=8 as void && void /require('bun:test')/;`, ".ts", false},
		{"assertion ends before instanceof", `const value=8 as unknown instanceof /require('bun:test')/.constructor;`, ".ts", false},
		{"namespace identifier statement", `function f(){const namespace=8;namespace;return {valueOf:()=>8}/2;}require('bun:test').test('native',()=>{});f();`, ".ts", true},
		{"module identifier statement", `function f(){const module=8;module;return {valueOf:()=>8}/2;}require('bun:test').test('native',()=>{});f();`, ".ts", true},
		{"namespace identifier call", `function f(){namespace();return {valueOf:()=>8}/2;}require('bun:test');`, ".ts", true},
		{"real namespace declaration", `namespace N{} /require('bun:test')/.test('');`, ".ts", false},
		{"qualified namespace declaration", `namespace N.Inner{} /require('bun:test')/.test('');`, ".ts", false},
		{"real module declaration", `module N{} /require('bun:test')/.test('');`, ".ts", false},
		{"ambient named module declaration", `declare module 'example'{} /require('bun:test')/.test('');`, ".ts", false},
		{"member decorator bare callee", `export {};class X{@require('bun:test').mock(()=>{}) method(){}}`, ".ts", true},
		{"member decorator optional callee", `export {};class X{@require?.('bun:test').mock(()=>{}) method(){}}`, ".ts", true},
		{"member decorator parenthesized callee", `export {};class X{@(require)('bun:test').mock(()=>{}) method(){}}`, ".ts", true},
		{"member decorator member callee", `class X{@loader.require('bun:test') method(){}}`, ".ts", false},
		{"member decorator regexp argument", `class X{@decorate(/require('bun:test')/) method(){}}`, ".ts", false},
		{"decorated method body regexp", `class X{@decorate method(){if(true){} /require('bun:test')/.test('');}}`, ".ts", false},
		{"decorated method body evidence", `class X{@decorate method(){require('bun:test');}}`, ".ts", true},
		{"JSX selfclosing slash space", `/** @jsx h */ const h=(...args)=>args;const view=<div><code / >require("bun:test")</div>;`, ".tsx", false},
		{"JSX selfclosing slash comment", `const view=<div><code / /* note */ >require("bun:test")</div>;`, ".tsx", false},
		{"JSX selfclosing slash line comment", "const view=<div><code / // note\n >require('bun:test')</div>;", ".tsx", false},
		{"JSX selfclosing retains expressions", `const view=<div><code value={require('bun:test')} / /* note */ >literal</div>;`, ".tsx", true},
		{"JSX qualified name spaces", `/** @jsx h */const h=(...args)=>args;const Foo={Bar:()=>null};const view=<Foo . Bar>require("bun:test")</Foo.Bar>;`, ".tsx", false},
		{"JSX qualified name comments", `const view=<Foo /* a */ . /* b */ Bar>require("bun:test")</Foo.Bar>;`, ".tsx", false},
		{"JSX qualified closing name trivia", `const view=<Foo.Bar>require("bun:test")</Foo /* a */ . /* b */ Bar>;`, ".tsx", false},
		{"JSX nested qualified name trivia", `const view=<Foo . Bar.Baz>require("bun:test")</Foo.Bar . Baz>;`, ".tsx", false},
		{"JSX qualified name retains expression", `const view=<Foo /* a */ . Bar>{require('bun:test')}</Foo . Bar>;`, ".tsx", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json":       `{}`,
				"case.test" + tc.ext: tc.source,
			})
			if _, got := New().Detect(root); got != tc.want {
				t.Fatalf("Detect = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestDetectBunGroupedModuleArguments(t *testing.T) {
	// Module-loading boundary exception: Detect reads these call expressions
	// statically; none of the fixture modules are loaded.
	cases := []struct {
		name   string
		source string
		want   bool
	}{
		{"require grouped literal", `require(('bun:test'));`, true},
		{"require nested grouped literal", `require(((('bun:test'))));`, true},
		{"import grouped literal", `import(('bun:test'));`, true},
		{"import nested grouped literal", `import(((('bun:test'))));`, true},
		{"literal group trivia", "require((/* open */(\n'bun:test'/* close */)));", true},
		{"grouped callee and argument", `((require))((('bun:test')));`, true},
		{"grouped argument trailing comma", `require((('bun:test')),);`, true},
		{"grouped require additional arguments", `require((('bun:test')),{},1,...[]);`, true},
		{"grouped import options", `import((('bun:test')), {with:{type:'json'}},);`, true},
		{"grouped require missing argument", `require(('bun:test'),,{});`, false},
		{"grouped import extra argument", `import(('bun:test'),{},{});`, false},
		{"grouped import spread options", `import(('bun:test'),...[]);`, false},
		{"grouped other module", `require((('vitest')));`, false},
		{"literal comma expression", `require(('bun:test','vitest'));`, false},
		{"literal final comma operand", `import(('vitest','bun:test'));`, false},
		{"nested comma expression", `require((('bun:test'),'vitest'));`, false},
		{"literal conditional operand", `import((true?'bun:test':'vitest'));`, false},
		{"literal conditional condition", `require(('bun:test'?'vitest':'other'));`, false},
		{"literal call argument", `require((String('bun:test')));`, false},
		{"literal call callee", `require((('bun:test')()));`, false},
		{"literal property expression", `import((('bun:test').value));`, false},
		{"literal concatenation", `require((('bun:test')+''));`, false},
		{"unclosed literal group", `require((('bun:test'));`, false},
		{"nontransparent callee", `(other,require)(('bun:test'));`, false},
		{"deep literal groups", `import(` + strings.Repeat("(", 10000) + `'bun:test'` + strings.Repeat(")", 10000) + `);`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json":  `{}`,
				"case.test.cjs": tc.source,
			})
			if _, got := New().Detect(root); got != tc.want {
				t.Fatalf("Detect = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestDetectBunExpressionBoundaryEvidence(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   bool
	}{
		{"superclass array object followed by regexp", `class X extends [{base:Object}][0].base {} /require('bun:test')/.test('');`, false},
		{"nested superclass array objects", `class X extends [[{base:Object}]][0][0].base {} /require('bun:test')/.test('');`, false},
		{"superclass array executable value", `class X extends [{base:require('bun:test').Test}][0].base {}`, true},
		{"superclass array executable body", `class X extends [{base:Object}][0].base {load(){require('bun:test');}}`, true},
		{"superclass array body regexp", `class X extends [{base:Object}][0].base {load(){if(true){} /require('bun:test')/.test('');}}`, false},
		{"superclass array following import", `class X extends [{base:Object}][0].base {} /require('vitest')/.test('');require('bun:test');`, true},
		{"superclass array class expression division", `const X=class extends [{base:Object}][0].base {} / require('bun:test');`, true},
		{"generator yield newline block", "function* example(){yield\n{} /require('bun:test')/.test('');}", false},
		{"generator yield comment newline block", "function* example(){yield/*\n*/{} /require('bun:test')/.test('');}", false},
		{"generator method yield newline block", "const x={*example(){yield\n{} /require('bun:test')/.test('');}};", false},
		{"generator yield newline block import", "function* example(){yield\n{require('bun:test');}}", true},
		{"generator yield newline following import", "function* example(){yield\n{} /require('vitest')/.test('');require('bun:test');}", true},
		{"generator same line object division", `function* example(){yield {} / require('bun:test');}`, true},
		{"generator same line literal division", `function* example(){yield 8 / require('bun:test');}`, true},
		{"nongenerator yield newline division", "function example(){const yield=8;yield\n/require('bun:test')/2;}", true},
		{"prefix increment regexp member", `++/require('bun:test')/.lastIndex;`, false},
		{"prefix decrement regexp member", `--/require('bun:test')/.lastIndex;`, false},
		{"prefix increment following import", `++/require('vitest')/.lastIndex;require('bun:test');`, true},
		{"prefix decrement following import", `--/require('vitest')/.lastIndex;require('bun:test');`, true},
		{"prefix increment executable operand", `++require('bun:test').value;`, true},
		{"prefix decrement executable operand", `--require('bun:test').value;`, true},
		{"postfix increment division operand", `let n=8;n++ / require('bun:test') / 2;`, true},
		{"postfix decrement division operand", `let n=8;n-- / require('bun:test') / 2;`, true},
		{"newline increment is prefix", "let n=8;n\n++/require('bun:test')/.lastIndex;", false},
		{"newline decrement is prefix", "let n=8;n\n--/require('bun:test')/.lastIndex;", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json":  `{}`,
				"case.test.cjs": tc.source,
			})
			if _, got := New().Detect(root); got != tc.want {
				t.Fatalf("Detect = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestDetectBunEvidenceReviewBoundaries(t *testing.T) {
	// Detection inspects these accepted source forms without executing them.
	// Pair native module loads with opaque text and changed runtime expressions.
	cases := []struct {
		name   string
		source string
		ext    string
		want   bool
	}{
		{"bitwise complement is runtime", `const a=(require < ~1,1 > ('bun:test'));`, ".ts", false},
		{"less equal is runtime", `const b=(require < 0 <= 1,1 > ('bun:test'));`, ".ts", false},
		{"runtime operator preserves later evidence", `const a=(require < ~1,1 > ('vitest'));require('bun:test');`, ".ts", true},
		{"negative literal type", `require<-1 | 1>('bun:test');`, ".ts", true},
		{"conditional type", `require<1 extends number ? 1 : 0>('bun:test');`, ".ts", true},
		{"asserted module literal", `const {test}=require('bun:test' as string);test('native',()=>{});`, ".ts", true},
		{"satisfies grouped module literal", `const {test}=await import(('bun:test' satisfies string));test('native',()=>{});`, ".ts", true},
		{"non-null module literal", `require('bun:test'!);`, ".ts", true},
		{"nested erased module wrappers", `require((('bun:test'! as string) satisfies string)!);`, ".tsx", true},
		{"prefix asserted module literal", `require(<string>('bun:test'));`, ".ts", true},
		{"nested prefix asserted module literal", `import((<string>(<unknown>'bun:test')));`, ".ts", true},
		{"prefix assertion preserves runtime module suffix", `require(<string>('bun:test'+'other'));`, ".ts", false},
		{"erased module with options", `import(('bun:test' as string),{});`, ".ts", true},
		{"erased module retains argument boundary", `import(('bun:test' as string),{},{});`, ".ts", false},
		{"assertion does not erase concatenation", `require(('bun:test' as string)+'other');`, ".ts", false},
		{"assertion does not erase comma", `require(('bun:test' as string,'vitest'));`, ".ts", false},
		{"assertion does not erase conditional", `require(('bun:test' as string)?'vitest':'other');`, ".ts", false},
		{"assertion does not erase member", `require(('bun:test' as string).value);`, ".ts", false},
		{"assertion does not erase call", `require(('bun:test' as string)());`, ".ts", false},
		{"asserted nonnative literal", `require('vitest' as 'bun:test');`, ".ts", false},
		{"module assertion is TypeScript only", `require('bun:test' as string);`, ".cjs", false},
		{"pending ordinary parameters", `function f(await=8,ratio=await/2){return require('bun:test');}f().test('native',()=>{});`, ".cjs", true},
		{"ordinary parameters inside async function", `async function outer(){function f(await=8,ratio=await/2){require('bun:test');}}`, ".cjs", true},
		{"parameter inner async function", `function f(value=async function(){await /require('bun:test')/.test('');}){}`, ".cjs", false},
		{"parameter inner generator function", `function f(value=function*(){yield /require('bun:test')/;}){}`, ".cjs", false},
		{"TSX generic opening trivia", `const load=< /* parameter */ T extends unknown>(value:T)=>require('bun:test');const closing='</T>';const {test}=load(0);test('native',()=>{});`, ".tsx", true},
		{"TSX generic opening line trivia", "const load=< // parameter\nT extends unknown>(value:T)=>require('bun:test');const closing='</T>';", ".tsx", true},
		{"TSX commented tag text", `const view=< /* tag */ T>require('bun:test')</T>;`, ".tsx", false},
		{"private async method", `class X{async #f(){await /require('bun:test')/.test('');}}`, ".cjs", false},
		{"private async generator method", `class X{async *#f(){await /require('bun:test')/.test('');yield /require('bun:test')/;}}`, ".cjs", false},
		{"private ordinary method shadows async", `async function outer(){class X{#f(){const await=8;return await/2;}}require('bun:test');}`, ".cjs", true},
		{"private async method does not taint next member", `class X{async #f(){} g(){const await=8;return await/2;}}require('bun:test');`, ".cjs", true},
		{"conditional decimal", `const ratio=true?.3:function(){} /2;require('bun:test').test('native',()=>{});`, ".cjs", true},
		{"conditional decimal regexp operand", `const value=true?.3:/require('bun:test')/.test('');`, ".cjs", false},
		{"optional chain remains member access", `loader?.require('bun:test');`, ".cjs", false},
		{"standalone ASI block", "0\n{}\n/require('bun:test')/.test('');", ".cjs", false},
		{"commented standalone ASI block", "0/*\n*/{}\n/require('bun:test')/.test('');", ".cjs", false},
		{"standalone ASI block in function", "function f(){0\n{}\n/require('bun:test')/.test('');}", ".cjs", false},
		{"ASI block retains following evidence", "0\n{}\n/require('vitest')/.test('');require('bun:test');", ".cjs", true},
		{"operand object keeps division", "const ratio=\n{}\n/2;require('bun:test');", ".cjs", true},
		{"generator template interpolation", "function* gen(){return `${yield /require('bun:test')/}`;}", ".cjs", false},
		{"ordinary template interpolation", "function f(){const await=8;return `${await/2}`;}require('bun:test').test('native',()=>{});", ".cjs", true},
		{"nested generator template interpolation", "function* gen(){return `${`${yield /require('bun:test')/}`}`;}", ".cjs", false},
		{"async template interpolation", "async function f(){return `${await /require('bun:test')/.test('')}`;}", ".cjs", false},
		{"template inner ordinary function", "async function f(){return `${function(){const await=8;return await/2;}}`;}require('bun:test');", ".cjs", true},
		{"template inner async function", "function f(){return `${async function(){await /require('bun:test')/.test('');}}`;}", ".cjs", false},
		{"template inner ordinary arrow", "function* f(){return `${()=>{const yield=8;return yield/require('bun:test');}}`;}", ".cjs", true},
		{"JSX expression inherits generator", `function* gen(){return <Code>{yield /require('bun:test')/}</Code>;}`, ".tsx", false},
		{"JSX expression inherits ordinary scope", `function f(){const await=8;return <Code>{await/2}</Code>;}require('bun:test');`, ".tsx", true},
		{"JSX expression inner async function", `function f(){return <Code>{async()=>await /require('bun:test')/.test('')}</Code>;}`, ".tsx", false},
		{"JSX expression inner ordinary function", `async function f(){return <Code>{function(){const await=8;return await/2;}}</Code>;}require('bun:test');`, ".tsx", true},
		{"const generic TSX", `const load=<const T extends unknown>(value:T)=>require('bun:test');const closing='</const>';const {test}=load(0);test('native',()=>{});`, ".tsx", true},
		{"const generic TSX trivia", `const load=< /* modifier */ const /* parameter */ T extends unknown>(value:T)=>require('bun:test');const closing='</const>';`, ".tsx", true},
		{"const generic TSX comma", `const load=<const T,>(value:T)=>require('bun:test');const closing='</const>';`, ".tsx", true},
		{"const JSX tag remains opaque", `const view=<const>require('bun:test')</const>;`, ".tsx", false},
		{"computed runtime type-candidate callee", `const a=(require < Math['random'](),1 > ('bun:test'));`, ".ts", false},
		{"grouped runtime type-candidate callee", `const b=(require < (Math.random)(),1 > ('bun:test'));`, ".ts", false},
		{"nested grouped runtime type-candidate callee", `const b=(require < ((Math.random))(),1 > ('bun:test'));`, ".ts", false},
		{"indexed access type remains valid", `require<Native['module']>('bun:test');`, ".ts", true},
		{"grouped function type remains valid", `require<((name:string)=>unknown)>('bun:test');`, ".ts", true},
		{"computed type member remains valid", `require<{[Symbol.iterator](): Iterator<unknown>}>('bun:test');`, ".ts", true},
		{"async generic arrow", `const f=async <T,>()=>await /require('bun:test')/.test('');`, ".ts", false},
		{"async return-typed arrow", `const g=async ():Promise<boolean>=>await /require('bun:test')/.test('');`, ".ts", false},
		{"async generic typed arrow", `const g=async <T,>():Promise<boolean>=>await /require('bun:test')/.test('');`, ".tsx", false},
		{"async typed block arrow", `const g=async ():Promise<boolean>=>{return await /require('bun:test')/.test('');};`, ".ts", false},
		{"async typed arrow retains executable argument", `const g=async ():Promise<unknown>=>await require('bun:test');`, ".ts", true},
		{"ordinary generic arrow keeps division", `const f=<T,>()=>{const await=8;return await/2;};require('bun:test');`, ".ts", true},
		{"async identifier call is not a function scope", `function f(){const await=8;const async=(x)=>x;async(await/2);}require('bun:test');`, ".cjs", true},
		{"async identifier conditional call", `function f(){const await=8;const async=()=>8;return true?async():await/2;}require('bun:test');`, ".ts", true},
		{"computed async object method", `const obj={async ['f'](){await /require('bun:test')/.test('');}};`, ".cjs", false},
		{"computed async class method", `class X{async ['f'](){await /require('bun:test')/.test('');}}`, ".cjs", false},
		{"computed async generator method", `const obj={async *['f'](){await /require('bun:test')/.test('');yield /require('bun:test')/;}};`, ".cjs", false},
		{"computed member key remains executable", `const obj={async [require('bun:test').name](){}};`, ".cjs", true},
		{"computed ordinary method shadows async", `async function outer(){const obj={['f'](){const await=8;return await/2;}};require('bun:test');}`, ".cjs", true},
		{"concise arrow ASI restores outer async", "async function f(){const g=()=>0\n await /require('bun:test')/.test('');}", ".cjs", false},
		{"concise arrow comment ASI restores outer async", "async function f(){const g=()=>0/*\n*/ await /require('bun:test')/.test('');}", ".cjs", false},
		{"concise arrow ASI restores outer generator", "function* f(){const g=()=>0\n yield /require('bun:test')/;}", ".cjs", false},
		{"concise arrow ASI before standalone block", "async function f(){const g=()=>0\n{}\n await /require('bun:test')/.test('');}", ".cjs", false},
		{"concise arrow division continues across newline", "function f(){const await=8;const g=()=>await\n/2;}require('bun:test');", ".cjs", true},
		{"concise arrow assertion continues across newline", "const f=async()=>8\nas number /2;require('bun:test');", ".ts", true},
		{"complete template literal assertion", "const {test}=require('bun:test' as `bun:test`);test('native',()=>{});", ".ts", true},
		{"interpolated template literal assertion", "const {test}=require('bun:test' as `bun:${string}`);test('native',()=>{});", ".ts", true},
		{"interpolated template literal satisfies", "const {test}=require('bun:test' satisfies `bun:${string}`);test('native',()=>{});", ".ts", true},
		{"nested template literal assertion", "require('bun:test' as `bun:${`test`}`);", ".ts", true},
		{"template literal assertion union", "require('bun:test' as `bun:${string}` | `other:${string}`);", ".ts", true},
		{"template literal generic type", "const {test}=require<`bun:${string}`>('bun:test');test('native',()=>{});", ".ts", true},
		{"template literal argument remains opaque", "require(`bun:test`);", ".ts", false},
		{"asserted template value remains opaque", "require(`bun:test` as string);", ".ts", false},
		{"template assertion keeps runtime concatenation", "require('bun:test' as `bun:${string}`+'other');", ".ts", false},
		{"template assertion does not create module literal", "require('other' as `bun:test`);", ".ts", false},
		{"regexp comparison is not a generic call", `const result=(require < /ordinary/,1 > ('bun:test'));`, ".ts", false},
		{"nested regexp comparison is not a generic call", `const result=(require < [/ordinary/],1 > ('bun:test'));`, ".ts", false},
		{"regexp comparison retains later native call", `const result=(require < /ordinary/,1 > ('vitest'));require('bun:test');`, ".ts", true},
		{"regexp comparison restores regexp lexical goal", `const result=(require < /ordinary/,1 > /require('bun:test')/.test(''));`, ".ts", false},
		{"generic tuple type remains valid", `require<[string,number]>('bun:test');`, ".ts", true},
		{"concise arrow negation ASI restores async", "async function f(){const g=()=>0\n!await /require(\"bun:test\")/.test(\"\");}", ".cjs", false},
		{"concise arrow complement ASI restores async", "async function f(){const g=()=>0\n~await /require('bun:test')/.test('');}", ".cjs", false},
		{"concise arrow commented punctuation ASI", "async function f(){const g=()=>0/*\n*/!await /require('bun:test')/.test('');}", ".cjs", false},
		{"concise arrow punctuation ASI retains executable argument", "async function f(){const g=()=>0\n!await require('bun:test');}", ".cjs", true},
		{"concise arrow newline division retains nonasync scope", "async function f(){const g=()=>await\n/require('bun:test')/2;}", ".cjs", true},
		{"concise arrow newline equality retains nonasync scope", "async function f(){const g=()=>0\n!=await/require('bun:test')/2;}", ".cjs", true},
		{"conditional alternate restores async scope", `async function f(flag){return flag?()=>0:await /require("bun:test")/.test("");}`, ".cjs", false},
		{"nested conditional alternate restores async scope", `async function f(a,b){return a?b?()=>0:await /require('bun:test')/.test(''):0;}`, ".cjs", false},
		{"conditional alternate retains executable argument", `async function f(flag){return flag?()=>0:await require('bun:test');}`, ".cjs", true},
		{"conditional inside arrow retains nonasync scope", `async function f(flag){return ()=>flag?0:await/require('bun:test')/2;}`, ".cjs", true},
		{"conditional closes only consequent arrow", `async function f(flag){return ()=>flag?()=>0:await/require('bun:test')/2;}`, ".cjs", true},
		{"conditional inside async arrow retains async scope", `function f(flag){return async()=>flag?0:await /require('bun:test')/.test('');}`, ".cjs", false},
		{"decorated generator establishes yield scope", `function decorate(){};class X{@decorate *f(){yield /require("bun:test")/;}}`, ".ts", false},
		{"called decorator generator establishes yield scope", `function decorate(){};class X{@decorate() *f(){yield /require('bun:test')/;}}`, ".ts", false},
		{"decorated computed generator establishes yield scope", `function decorate(){};class X{@decorate *['f'](){yield /require('bun:test')/;}}`, ".ts", false},
		{"decorated generator body remains executable", `function decorate(){};class X{@decorate *f(){yield require('bun:test');}}`, ".ts", true},
		{"decorated generator argument remains executable", `function decorate(...args:any[]){};class X{@decorate(require('bun:test')) *f(){yield /ordinary/;}}`, ".ts", true},
		{"decorated generator regexp argument remains opaque", `function decorate(...args:any[]){};class X{@decorate(/require('bun:test')/) *f(){yield /ordinary/;}}`, ".ts", false},
		{"decorator argument multiplication retains member transition", `function decorate(...args:any[]){};class X{@decorate(2*3) *f(){yield require('bun:test');}}`, ".ts", true},
		{"decorated generator preserves field multiplication", `function decorate(){};class X{@decorate *f(){yield /ordinary/;} value=2*require('bun:test');}`, ".ts", true},
		{"JSX whitespace before closing slash", `const view=<code>require("bun:test")< /code>;`, ".tsx", false},
		{"JSX block comment before closing slash", `const view=<code>require("bun:test")< /* close */ /code>;`, ".tsx", false},
		{"JSX line comment before closing slash", "const view=<code>require('bun:test')< // close\n /code>;", ".tsx", false},
		{"JSX fragment whitespace before closing slash", `const view=<>require("bun:test")< / >;`, ".tsx", false},
		{"JSX fragment comment before closing slash", `const view=<>require("bun:test")< /* close */ / >;`, ".tsx", false},
		{"JSX nested closing slash trivia", `const view=<div><code>require("bun:test")< /* code */ /code>< /div>;`, ".tsx", false},
		{"JSX closing slash trivia retains expression", `const view=<code>{require('bun:test')}< /* close */ /code>;`, ".tsx", true},
		{"JSX fragment closing slash trivia retains expression", `const view=<>{require('bun:test')}< /* close */ / >;`, ".tsx", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json":       `{}`,
				"case.test" + tc.ext: tc.source,
			})
			if _, got := New().Detect(root); got != tc.want {
				t.Fatalf("Detect = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestDetectBunEvidenceGrammarBoundaries(t *testing.T) {
	// These native-valid pairs distinguish erased type syntax from executable
	// expressions, and restore lexical scope only at actual ASI boundaries.
	cases := []struct {
		name   string
		source string
		ext    string
		want   bool
	}{
		{"class-arrow-field-continuation", `class X{field=(()=>{}) && require("bun:test");}new X().field.test("native",()=>{});`, ".ts", true},
		{"class-function-field-continuation", `class X{field=(function(){}) && require("bun:test");}console.log(typeof new X().field.test);`, ".ts", true},
		{"class async arrow field continuation", `class X{field=(async()=>{}) && require("bun:test");}`, ".ts", true},
		{"class nested function field continuation", `class X{field=(function(){function inner(){}}) && require("bun:test");}`, ".ts", true},
		{"class field continuation regexp remains opaque", `class X{field=(()=>{}) && /require("bun:test")/.test("");}`, ".ts", false},
		{"class method ends before next initialized field", `class X{method(){} field=require("bun:test");}`, ".ts", true},
		{"generic-constraint-function-type", `function f<T extends ()=>number>(){}await /require("bun:test")/.test("");console.log("generic-constraint-ok");`, ".ts", false},
		{"generic-return-function-type", `async function f(): Promise<()=>number> {return ()=>0;}await /require("bun:test")/.test("");console.log("generic-return-ok");`, ".ts", false},
		{"generic constraint preserves actual module load", `function f<T extends ()=>number>(){}await require("bun:test");`, ".ts", true},
		{"generic return preserves actual module load", `async function f(): Promise<()=>number> {return ()=>0;}await require("bun:test");`, ".ts", true},
		{"generic constraint retains nonasync runtime body", `function f<T extends ()=>number>(){const await=8;await/require("bun:test");}`, ".ts", true},
		{"nested generic function type retains outer async body", `async function f<T extends {callback:()=>Promise<()=>number>}>(){await /require("bun:test")/.test("");}`, ".ts", false},
		{"terminated-method-constraint", `function f<T extends {method():void;}>(){} /require("bun:test")/.test("");console.log("terminated-method-constraint-ok");`, ".ts", false},
		{"async-method-constraint", `async function f<T extends {method():void}>(){await /require("bun:test")/.test("");}await f();console.log("async-method-constraint-ok");`, ".ts", false},
		{"constraint method does not erase actual function load", `function f<T extends {method():void;}>(){require("bun:test");}`, ".ts", true},
		{"generic constraint methods preserve async scope", `async function f<T extends {method():void; other<U>():U}>(){await /require("bun:test")/.test("");}`, ".ts", false},
		{"ambient-annotation-literal-asi", "declare function f():number\n0/await /require(\"bun:test\")/.test(\"\");console.log(\"ambient-literal-ok\");", ".ts", false},
		{"variable-annotation-literal-asi", "let x:number\n0/await /require(\"bun:test\")/.test(\"\");console.log(\"variable-literal-ok\");", ".ts", false},
		{"ambient annotation string ASI", "declare function f():string\n\"value\"/await /require(\"bun:test\")/.test(\"\");", ".ts", false},
		{"variable annotation decimal ASI", "let x:number\n.5/await /require(\"bun:test\")/.test(\"\");", ".ts", false},
		{"literal ASI preserves nonasync scope", "function f(){let x:number\n0/await/require(\"bun:test\");}", ".ts", true},
		{"literal ASI preserves actual load", "let x:number\n0/await require(\"bun:test\");", ".ts", true},
		{"unfinished annotation continues with literal type", "let x:number |\n0\nrequire(\"bun:test\");", ".ts", true},
		{"declare-global-block", `export {};declare global {interface Window {custom:string}} /require("bun:test")/.test("");console.log("ambient-global-ok");`, ".ts", false},
		{"declare global preserves subsequent module load", `export {};declare global {interface Window {custom:string}} require("bun:test");`, ".ts", true},
		{"global object method stays an expression", `const x={global(){return 8;}};x.global()/require("bun:test");`, ".ts", true},
		{"global class member preserves body load", `class X{global(){return require("bun:test");}}`, ".ts", true},
		{"legacy-html-close-comment", "0\n--> require(\"bun:test\")\nconsole.log(\"done\");", ".cjs", false},
		{"HTML close comment at source start", "--> require(\"bun:test\")\nconsole.log(\"done\");", ".cjs", false},
		{"HTML close comment after indented CRLF", "0\r\n \t--> require(\"bun:test\")\r\nconsole.log(\"done\");", ".cjs", false},
		{"HTML close comment after Unicode line terminator", "0\u2028--> require(\"bun:test\")\u2028console.log(\"done\");", ".cjs", false},
		{"HTML close comment does not swallow next line", "--> require(\"ordinary\")\nrequire(\"bun:test\");", ".cjs", true},
		{"same-line decrement comparison is executable", `let x=2;const value=x-->require("bun:test");`, ".cjs", true},
		{"string close marker does not hide subsequent load", `const text="-->";require("bun:test");`, ".cjs", true},
		{"JSX close marker text stays opaque", "const x=<div>\n--> require(\"bun:test\")\n</div>;", ".tsx", false},
		{"JSX close marker text preserves executable container", "const x=<div>\n--> require(\"ordinary\")\n{require(\"bun:test\")}</div>;", ".tsx", true},
		{"runtime-object-spread", `const value=(require < {...{}},1 > ("bun:test"));console.log(value);`, ".ts", false},
		{"tuple rest remains a type", `require<[...string[]]>("bun:test");`, ".ts", true},
		{"function rest remains a type", `require<(...values:string[])=>void>("bun:test");`, ".ts", true},
		{"object spread retains real module load", `const value={...require("bun:test")};`, ".ts", true},
		{"runtime-yield-type-candidate", `function* g(){const value=(require < (yield 1),1 > ("bun:test"));console.log(value);}const it=g();it.next();it.next(0);`, ".ts", false},
		{"delegated yield remains runtime", `function* g(){const value=(require < (yield* [1]),1 > ("bun:test"));}`, ".ts", false},
		{"yield contextual identifier type", `require<yield>("bun:test");`, ".ts", true},
		{"yield conditional type", `require<yield extends number ? 1 : 0>("bun:test");`, ".ts", true},
		{"yield and global remain type members", `require<{yield:number; global():void}>("bun:test");`, ".ts", true},
		{"yield predicate parameter remains a type", `require<(yield:unknown)=>yield is -1>("bun:test");`, ".ts", true},
		{"yield identifier operand remains runtime", `const is=1;function* g(){const value=(require < (yield is),1 > ("bun:test"));}`, ".ts", false},
		{"negative-type-predicate", `require<(x:unknown)=>x is -1>("bun:test").test("native",()=>{});`, ".ts", true},
		{"negative-assertion-predicate", `require<(x:unknown)=>asserts x is -1>("bun:test").test("native",()=>{});`, ".ts", true},
		{"negative predicate union", `require<(x:unknown)=>x is -1 | -2>("bun:test");`, ".ts", true},
		{"runtime negative yield is not a predicate", `function* g(){const value=(require < (yield -1),1 > ("bun:test"));}`, ".ts", false},
		{"generic-member-after-void", "require<{foo():void\nbar<T>():T}>(\"bun:test\").test(\"native\",()=>{});", ".ts", true},
		{"nested generic type member after void", "require<{foo():void\nbar<T extends {value:U},U=number>(value:T):U}>(\"bun:test\");", ".ts", true},
		{"negative template interpolation type", "const {test}=require<`${-1}`>(\"bun:test\");test(\"native\",()=>{});", ".ts", true},
		{"negative template interpolation union", "const {test}=require<`x${-1 | -2}`>(\"bun:test\");test(\"native\",()=>{});", ".ts", true},
		{"negative runtime operand is not a type", `const value=(require < -Number(1),1 > ('bun:test'));console.log(value);`, ".ts", false},
		{"tagged template comparison is not a type", "const value=(require < String.raw`ordinary`,1 > (\"bun:test\"));console.log(value);", ".ts", false},
		{"tagged template interpolation is runtime", "const value=(require < String.raw`x${-1}`,1 > ('bun:test'));console.log(value);", ".ts", false},
		{"tagged comparison restores regexp goal", "const value=(require < String.raw`ordinary`,1 > /require('bun:test')/.test(''));console.log(value);", ".ts", false},
		{"template type operator remains erased", "require<keyof `ordinary`>('bun:test').test('native',()=>{});", ".ts", true},
		{"object method implementation is runtime", `const value=(require < {valueOf(){return 1;}},1 > ('bun:test'));console.log(value);`, ".ts", false},
		{"generic object method implementation is runtime", `const value=(require < {valueOf<T>(){return 1;}},1 > ('bun:test'));console.log(value);`, ".ts", false},
		{"computed object method implementation is runtime", `const value=(require < {['valueOf'](){return 1;}},1 > ('bun:test'));console.log(value);`, ".ts", false},
		{"method comparison restores regexp goal", `const value=(require < {valueOf(){return 1;}},1 > /require('bun:test')/.test(''));console.log(value);`, ".ts", false},
		{"method implementation retains executable load", `const value=(require < {valueOf(){require('bun:test').test('native',()=>{});return 1;}},1 > ('ordinary'));console.log(value);`, ".ts", true},
		{"object method signature with object return", `require<{valueOf(): {value:number}}>('bun:test').test('native',()=>{});`, ".ts", true},
		{"generic object method signature", `require<{valueOf<T>():T}>('bun:test').test('native',()=>{});`, ".ts", true},
		{"function type object return is not implementation", `require<()=>{value:number}>('bun:test').test('native',()=>{});`, ".ts", true},
		{"method signature returning function type", `require<{valueOf():()=>{value:number}}>('bun:test').test('native',()=>{});`, ".ts", true},
		{"object property generic function type", `require<{valueOf:<T>()=>{value:T}}>('bun:test').test('native',()=>{});`, ".ts", true},
		{"async method does not taint computed sibling", `class X{async f(){} ['g'](){const await=8;return await/2;}}require('bun:test').test('native',()=>{});`, ".cjs", true},
		{"async method does not taint computed parameters", `class X{async f(){} ['g'](await=8,ratio=await/2){return ratio;}}require('bun:test').test('native',()=>{});`, ".cjs", true},
		{"private async method does not taint computed sibling", `class X{async #f(){} ['g'](){const await=8;return await/2;}}require('bun:test').test('native',()=>{});`, ".cjs", true},
		{"async generator does not taint computed sibling", `class X{async *f(){} ['g'](){const await=8;return await/2;}}require('bun:test').test('native',()=>{});`, ".cjs", true},
		{"following async computed method retains scope", `class X{async f(){} async ['g'](){await /require('bun:test')/.test('');}}`, ".cjs", false},
		{"numeric ASI restores enclosing async scope", "async function f(){const g=()=>0\n0/await /require('bun:test')/.test('');}", ".cjs", false},
		{"string ASI restores enclosing async scope", "async function f(){const g=()=>0\n'0'/await /require('bun:test')/.test('');}", ".cjs", false},
		{"fraction ASI restores enclosing async scope", "async function f(){const g=()=>0\n.5/await /require('bun:test')/.test('');}", ".cjs", false},
		{"commented literal ASI restores enclosing scope", "async function f(){const g=()=>0/*\n*/\"0\"/await /require('bun:test')/.test('');}", ".cjs", false},
		{"literal ASI closes nested concise arrows", "async function f(){const g=()=>()=>0\n\"0\"/await /require('bun:test')/.test('');}", ".cjs", false},
		{"literal ASI retains executable await operand", "async function f(){const g=()=>0\n0/await require('bun:test');}", ".cjs", true},
		{"unfinished arrow retains literal continuation", "async function f(){const g=()=>0+\n1/await /require('bun:test')/2;}", ".cjs", true},
		{"division continues concise arrow across newline", "async function f(){const g=()=>0\n/await /require('bun:test')/2;}", ".cjs", true},
		{"call continues concise arrow across newline", "async function f(){const g=()=>0\n(await/require('bun:test'));}", ".cjs", true},
		{"computed access continues concise arrow", "async function f(){const g=()=>[0]\n[await/require('bun:test')];}", ".cjs", true},
		{"tagged template continues concise arrow", "async function f(){const g=()=>String.raw\n`${await/require('bun:test')}`;}", ".cjs", true},
		{"tagged template retains actual async arrow scope", "function f(){const g=async()=>String.raw\n`${await /require('bun:test')/}`;}", ".cjs", false},
		{"debugger after expression ASI", "0\ndebugger\n/require('bun:test')/.test('');", ".cjs", false},
		{"return after expression ASI", "function f(){0\nreturn\n{}\n/require('bun:test')/.test('');}", ".cjs", false},
		{"break after expression ASI", "while(false){0\nbreak\n{}\n/require('bun:test')/.test('');}", ".cjs", false},
		{"continue after expression ASI", "while(false){0\ncontinue\n{}\n/require('bun:test')/.test('');}", ".cjs", false},
		{"labeled break after expression ASI", "outer:while(false){0\nbreak outer\n{}\n/require('bun:test')/.test('');}", ".cjs", false},
		{"labeled continue after expression ASI", "outer:while(false){0\ncontinue outer\n{}\n/require('bun:test')/.test('');}", ".cjs", false},
		{"return retains same-line object division", "function f(){0\nreturn {valueOf:()=>8}/require('bun:test');}", ".cjs", true},
		{"debugger ASI retains following load", "0\ndebugger\n/require('other')/.test('');require('bun:test').test('native',()=>{});", ".cjs", true},
		{"restricted keyword property names stay expressions", "const obj={return:8,debugger:8,break:8,continue:8};obj.\ndebugger/2;require('bun:test').test('native',()=>{});", ".cjs", true},
		{"restricted keyword type members stay types", "type Control={\nreturn(): {value:number};\ndebugger: number;\nbreak: number;\ncontinue: number;};require<Control>('bun:test').test('native',()=>{});", ".ts", true},
		{"runtime class comparison is not a type", `const value=(require < class {},1 > ("bun:test"));console.log(value);`, ".ts", false},
		{"named runtime class comparison is not a type", `const value=(require < class Example {},1 > ("bun:test"));console.log(value);`, ".ts", false},
		{"runtime class comparison restores regexp goal", `const value=(require < class {},1 > /require("bun:test")/.test(""));`, ".ts", false},
		{"runtime class body still loads modules", `const value=(require < class {field=require("bun:test")},1 > ("ordinary"));`, ".ts", true},
		{"class named type member remains erased", `require<{class: unknown}>("bun:test").test("native",()=>{});`, ".ts", true},
		{"negative keyof literal type", `require<keyof -1>("bun:test").test("native",()=>{});`, ".ts", true},
		{"negative keyof grouped literal type", `require<keyof (-1)>("bun:test").test("native",()=>{});`, ".ts", true},
		{"negative keyof other module", `require<keyof -1>("ordinary");`, ".ts", false},
		{"runtime subtraction stays executable", `const value=(require < 0-1,1 > ("bun:test"));`, ".ts", false},
		{"newline void method type", "require<{foo():void\nbar():void}>(\"bun:test\").test(\"native\",()=>{});", ".ts", true},
		{"newline void property type", "require<{foo:void\nbar:string}>(\"bun:test\").test(\"native\",()=>{});", ".ts", true},
		{"commented newline void method type", "require<{foo():void/*\n*/bar():void}>(\"bun:test\");", ".ts", true},
		{"nested parameter newline method type", "require<{foo():void\nbar(value:(n:number)=>number):void}>(\"bun:test\");", ".ts", true},
		{"newline void type other module", "require<{foo:void\nbar:string}>(\"ordinary\");", ".ts", false},
		{"nonvoid-newline-type-member", "const {test}=require<{a(): number\n test(name:string, cb:()=>void): void}>(\"bun:test\");\ntest(\"native\",()=>{});\n", ".ts", true},
		{"newline grouped return type member", "require<{a():(number|string)\n test(name:string, cb:()=>void):void}>(\"bun:test\");", ".ts", true},
		{"newline generic return type member", "require<{a():Array<number>\n test<T>(name:string, cb:()=>T):void}>(\"bun:test\");", ".ts", true},
		{"newline tuple return type member", "require<{a():[number,...string[]]\n test(name:string, cb:()=>void):void}>(\"bun:test\");", ".ts", true},
		{"newline object return type member", "require<{a():{value:number}\n test(name:string, cb:()=>void):void}>(\"bun:test\");", ".ts", true},
		{"newline predicate return type member", "require<{a(value:unknown):value is number\n test(name:string, cb:()=>void):void}>(\"bun:test\");", ".ts", true},
		{"newline function return type member", "require<{a():()=>number\n test(name:string, cb:()=>void):void}>(\"bun:test\");", ".ts", true},
		{"newline generic return other module", "require<{a():Array<number>\n test():void}>(\"ordinary\");", ".ts", false},
		{"unfinished type operator before newline", "require<{a():keyof\n test}>(\"bun:test\");", ".ts", true},
		{"void-type-assertion-comparison", `const result=(require < void <number>0,1 > ("bun:test")); console.log("RESULT",result);`, ".ts", false},
		{"void-object-comparison", `const result=(require < void {},1 > ("bun:test")); console.log("RESULT",result);`, ".ts", false},
		{"await-object-comparison", `const result=(require < await {},1 > ("bun:test")); console.log("RESULT",result);`, ".ts", false},
		{"yield object comparison", `function* g(){return (require < yield {},1 > ("bun:test"));}`, ".ts", false},
		{"await asserted operand comparison", `const result=(require < await <number>0,1 > ("bun:test"));`, ".ts", false},
		{"yield asserted operand comparison", `function* g(){return (require < yield <number>0,1 > ("bun:test"));}`, ".ts", false},
		{"unary object operand retains actual load", `void {value:require("bun:test")};`, ".ts", true},
		{"unary asserted operand retains actual load", `void <unknown>require("bun:test");`, ".ts", true},
		{"contextual await generic type", `require<await<number>>("bun:test");`, ".ts", true},
		{"contextual yield generic type", `require<yield<number>>("bun:test");`, ".ts", true},
		{"contextual await generic array type", `require<await<number>[]>("bun:test");`, ".ts", true},
		{"contextual yield generic indexed type", `require<yield<{value:number}>["value"]>("bun:test");`, ".ts", true},
		{"contextual unary names remain members", `require<{void():{};await<T>():T;yield:()=>{}}>("bun:test");`, ".ts", true},
		{"newline void operand remains runtime", "const value=(require < void\n1,1 > ('bun:test'));", ".ts", false},
		{"optional generic method type", `require<{method?<T>():T}>("bun:test").test("native",()=>{});`, ".ts", true},
		{"optional constrained generic method type", `require<{method?<T extends object = {}>():T}>("bun:test");`, ".ts", true},
		{"optional generic other module", `require<{method?<T>():T}>("ordinary");`, ".ts", false},
		{"runtime ternary before grouped module", `const value=(require < true ? 0 : 1,1 > ('bun:test'));`, ".ts", false},
		{"unannotated ambient signature regexp ASI", "declare function f()\n/require(\"bun:test\")/.test(\"\");", ".ts", false},
		{"commented unannotated ambient signature regexp ASI", "declare function f()/*\n*//require(\"bun:test\")/.test(\"\");", ".ts", false},
		{"unannotated ambient signature preserves following load", "declare function f()\n/require(\"ordinary\")/.test(\"\");require(\"bun:test\");", ".ts", true},
		{"unannotated ambient signature before statement", "declare function f()\nif(true){} /require('bun:test')/.test('');", ".ts", false},
		{"real unannotated function preserves division", "const value=function(){}\n/require('bun:test');", ".ts", true},
		{"erased alias arrow preserves top level await", "type F=()=>number\n`${await /require(\"bun:test\")/.test(\"\")}`;", ".ts", false},
		{"erased nested alias arrows preserve await", "type F=()=>()=>number\n`${await /require(\"bun:test\")/.test(\"\")}`;", ".ts", false},
		{"erased annotation arrow preserves await", "let callback:()=>number\n`${await /require(\"bun:test\")/.test(\"\")}`;", ".ts", false},
		{"erased arrow keeps actual load", "type F=()=>number\n`${await require(\"bun:test\")}`;", ".ts", true},
		{"runtime arrow retains nonasync template scope", "function f(){const g=()=>String.raw\n`${await/require('bun:test')}`;}", ".cjs", true},
		{"erased arrow does not change enclosing nonasync scope", "function f(){const await=8;type F=()=>number\n`${await/require('bun:test')}`;}", ".ts", true},
		{"using of binding before regexp", `for(using of of /require("bun:test")/.exec("") || []){}`, ".ts", false},
		{"using of commented binding before regexp", `for(using /*binding*/ of /*separator*/ of /require("bun:test")/.exec("") || []){}`, ".ts", false},
		{"using other binding before regexp", `for(using resource of /require("bun:test")/.exec("") || []){}`, ".ts", false},
		{"using iteration identifier before regexp", `let using;for((using) of /require("bun:test")/.exec("") || []){}`, ".ts", false},
		{"using of binding retains actual load", `for(using of of require("bun:test").entries || []){}`, ".ts", true},
		{"using declaration retains division", `const using=8;using/require("bun:test");`, ".ts", true},
		{"decorator-named-async", "export {};\nfunction async(...args:any[]){}\nclass X{@async f(){const await=8;return await/require(\"bun:test\").test(\"native\",()=>{});}}\nnew X().f();\n", ".ts", true},
		{"decorator async keeps global await identifier", "export {};\nfunction async(...args:any[]){}\nglobalThis.await=8;class X{@async f(){return await/require(\"bun:test\").test(\"native\",()=>{});}}new X().f();", ".ts", true},
		{"decorator async before generator keeps ordinary await", `function async(){};class X{@async *f(){const await=8;return await/require("bun:test");}}`, ".ts", true},
		{"decorator async generator retains yield", `function async(){};class X{@async *f(){yield /require("bun:test")/;}}`, ".ts", false},
		{"decorated async method retains await", `class X{@decorate async f(){await /require("bun:test")/.test("");}}`, ".ts", false},
		{"decorated async generator retains await", `class X{@decorate async *f(){await /require("bun:test")/.test("");}}`, ".ts", false},
		{"called async decorator stays ordinary", `function async(){};class X{@async() f(){const await=8;return await/require("bun:test");}}`, ".ts", true},
		{"using-function-type-annotation", "using resource:()=>unknown = (await /require(\"bun:test\")/.test(\"\"), {[Symbol.dispose](){}});\nconsole.log(\"using-ok\");\n", ".ts", false},
		{"await using function annotation", `await using resource:()=>unknown = (await /require("bun:test")/.test(""), {[Symbol.asyncDispose](){}});`, ".ts", false},
		{"using annotation after ASI", "0\nusing resource:()=>unknown = (await /require(\"bun:test\")/.test(\"\"), {[Symbol.dispose](){}});", ".ts", false},
		{"await using annotation after ASI", "0\nawait using resource:()=>unknown = (await /require(\"bun:test\")/.test(\"\"), {[Symbol.asyncDispose](){}});", ".ts", false},
		{"commented await using annotation", `await /*declaration*/ using /*binding*/ resource:()=>unknown = (await /require("bun:test")/.test(""), {[Symbol.asyncDispose](){}});`, ".ts", false},
		{"using generic function annotation", `using resource:<T>()=>T = (await /require("bun:test")/.test(""), {[Symbol.dispose](){}});`, ".ts", false},
		{"using annotation retains actual load", `using resource:()=>unknown = (await require("bun:test"), {[Symbol.dispose](){}});`, ".ts", true},
		{"using contextual call is not declaration", `using(()=>await/require("bun:test"));`, ".ts", true},
		{"using contextual member is not declaration", `using.value=()=>await/require("bun:test");`, ".ts", true},
		{"using method does not start declaration", `const holder={using(resource:()=>unknown){return await/require("bun:test");}};`, ".ts", true},
		{"using identifier ASI before async regexp", "const using=0;using\nawait /require(\"bun:test\")/.test(\"\");", ".ts", false},
		{"empty-destructure-function-annotation", "const {}:()=>unknown = (await /require(\"bun:test\")/.test(\"\"), ()=>{});\nconsole.log(\"destructure-ok\");\n", ".ts", false},
		{"empty array binding annotation", `const []:()=>unknown = (await /require("bun:test")/.test(""), []);`, ".ts", false},
		{"elided array binding annotation", `const [,,]:()=>unknown = (await /require("bun:test")/.test(""), []);`, ".ts", false},
		{"nested identifier free binding annotation", `const {value:[{},[]]}:()=>unknown = (await /require("bun:test")/.test(""), {value:[{},[]]});`, ".ts", false},
		{"empty binding annotation retains actual load", `const {}:()=>unknown = (await require("bun:test"), {});`, ".ts", true},
		{"destructuring default retains actual arrow scope", `const {value=()=>await/require("bun:test")}:object = {};`, ".ts", true},
		{"empty binding typed inside ordinary function", `function f(){const await=8;const {}:()=>unknown = await/require("bun:test");}`, ".ts", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json":       `{}`,
				"case.test" + tc.ext: tc.source,
			})
			if _, got := New().Detect(root); got != tc.want {
				t.Fatalf("Detect = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestDetectBunEvidenceASIAndRuntimeTypes(t *testing.T) {
	// Exact accepted-source review fixtures are paired with real module loads
	// and opaque regexp text at the neighboring declaration/type boundaries.
	cases := []struct {
		name   string
		source string
		ext    string
		want   bool
	}{
		{"readonly-newline", "const {test}=require<{foo:void\nreadonly bar:string}>(\"bun:test\");test(\"native-readonly\",()=>{});", ".ts", true},
		{"get-newline", "const {test}=require<{foo:void\nget bar():string}>(\"bun:test\");test(\"native-get\",()=>{});", ".ts", true},
		{"readonly optional newline member", "require<{foo:void\nreadonly bar?:string}>(\"bun:test\");", ".ts", true},
		{"getter after grouped return type", "require<{foo():(number|string)\nget bar():string}>(\"bun:test\");", ".ts", true},
		{"modifier names remain property names", "require<{foo:void\nreadonly:string\nget():string}>(\"bun:test\");", ".ts", true},
		{"readonly newline other module", "require<{foo:void\nreadonly bar:string}>(\"ordinary\");", ".ts", false},
		{"get runtime call remains executable", "const get=()=>1;const value=(require < void\nget(),1 > (\"bun:test\"));", ".ts", false},
		{"type-after-asi", "const value=0\ntype Alias=number\n/require(\"bun:test\")/.test(\"\");console.log(\"TYPE_ASI_OK\");", ".ts", false},
		{"type alias after expression in function", "function f(){0\ntype Alias=number\n/require(\"bun:test\")/.test(\"\");}", ".ts", false},
		{"generic type alias after ASI", "0\ntype Alias<T>={value:T}\n/require(\"bun:test\")/.test(\"\");", ".tsx", false},
		{"type alias ASI preserves actual module", "const value=0\ntype Alias=number\nrequire(\"bun:test\");", ".ts", true},
		{"contextual type call after ASI", "const type=(value)=>value;0\ntype(()=>{require(\"bun:test\");});", ".ts", true},
		{"contextual type call keeps regexp opaque", "const type=(value)=>value;0\ntype(()=>/require(\"bun:test\")/.test(\"\"));", ".ts", false},
		{"await-predicate", `require<(await:unknown)=>await is number>("bun:test").test("native-await-predicate",()=>{});`, ".ts", true},
		{"await-assertion", `require<(await:unknown)=>asserts await is number>("bun:test").test("native-await-assertion",()=>{});`, ".ts", true},
		{"await assertion without narrowing", `require<(await:unknown)=>asserts await>("bun:test");`, ".ts", true},
		{"yield assertion remains a predicate", `require<(yield:unknown)=>asserts yield is number>("bun:test");`, ".ts", true},
		{"await is runtime operand outside predicate", `const is=0;const value=(require < (await is),1 > ("bun:test"));`, ".ts", false},
		{"decorated-computed", `export {};function dec(){};class X{@dec ["f"]():void{require("bun:test").test("native",()=>{});}}new X().f();`, ".ts", true},
		{"called decorator computed method", `function dec(){};class X{@dec() ["f"]():void{require("bun:test");}}`, ".ts", true},
		{"parenthesized decorator computed method", `const registry={dec(){}};class X{@(registry["dec"]) ["f"]():void{require("bun:test");}}`, ".ts", true},
		{"decorated computed key is executable", `function dec(){};class X{@dec [require("bun:test").name]():void{}}`, ".ts", true},
		{"decorated computed async method keeps regexp opaque", `function dec(){};class X{@dec async ["f"]():Promise<void>{await /require("bun:test")/.test("");}}`, ".ts", false},
		{"decorator argument computed access keeps regexp opaque", `function dec(...args:any[]){};class X{@dec([/require("bun:test")/]) ["f"]():void{}}`, ".ts", false},
		{"alias-iife", "type X=number\n(()=>{require(\"bun:test\").test(\"native\",()=>{});})();", ".ts", true},
		{"variable-iife", "let x:number\n(()=>{require(\"bun:test\").test(\"native\",()=>{});})();", ".ts", true},
		{"ambient-iife", "declare function f():number\n(()=>{require(\"bun:test\").test(\"native\",()=>{});})();", ".ts", true},
		{"unannotated ambient IIFE", "declare function f()\n(()=>{require(\"bun:test\");})();", ".ts", true},
		{"function type annotation before IIFE", "let callback:()=>number\n(()=>{require(\"bun:test\");})();", ".ts", true},
		{"unfinished alias continues grouped function type", "type X=number |\n(()=>number)\n(()=>{require(\"bun:test\");})();", ".ts", true},
		{"completed alias before async IIFE keeps regexp opaque", "type X=number\n(async()=>{await /require(\"bun:test\")/.test(\"\");})();", ".ts", false},
		{"completed variable before async IIFE keeps regexp opaque", "let x:number\n(async()=>{await /require(\"bun:test\")/.test(\"\");})();", ".ts", false},
		{"completed ambient signature before async IIFE keeps regexp opaque", "declare function f():number\n(async()=>{await /require(\"bun:test\")/.test(\"\");})();", ".ts", false},
		{"import query continues across newline", "type X=import\n(\"ordinary\").Value\n(async()=>{await /require(\"bun:test\")/.test(\"\");})();", ".ts", false},
		{"ambient import query before IIFE", "declare function f(): import\n(\"ordinary\").Value\n(()=>{require(\"bun:test\");})();", ".ts", true},
		{"type query before separate string expression", "type Loader=typeof require\n('bun:test');", ".ts", false},
		{"type query before commented string expression", "type Loader=typeof require/*\n*/('bun:test');", ".tsx", false},
		{"generic type query before separate string expression", "type Loader=typeof require<A,B>\n('bun:test');", ".ts", false},
		{"variable type query before separate string expression", "let loader:typeof require\n('bun:test');", ".ts", false},
		{"ambient type query before separate string expression", "declare function loader():typeof require\n('bun:test');", ".ts", false},
		{"type query before separate actual load", "type Loader=typeof require\n(require('bun:test'));", ".ts", true},
		{"runtime typeof keeps multiline call", "const loader=typeof require\n('bun:test');", ".ts", true},
		{"runtime require keeps multiline generic call", "require<A,B>\n('bun:test');", ".ts", true},
		{"import type query keeps multiline module evidence", "type Loader=typeof import\n('bun:test');", ".ts", true},
		{"runtime call continues concise arrow", "const f=()=>0\n(()=>{require(\"bun:test\");})();", ".ts", true},
		{"async-arrow-comparison", `const value=(require < (async x=>1),1 > ("bun:test"));console.log("RESULT",value);`, ".ts", false},
		{"async arrow comparison restores regexp goal", `const value=(require < (async x=>1),1 > /require("bun:test")/.test(""));`, ".ts", false},
		{"async arrow body keeps regexp opaque", `const value=(require < (async x=>await /require("bun:test")/.test("")),1 > ("ordinary"));`, ".ts", false},
		{"async arrow body retains module load", `const value=(require < (async x=>require("bun:test")),1 > ("ordinary"));`, ".ts", true},
		{"async named function type parameter", `require<(async:unknown)=>unknown>("bun:test");`, ".ts", true},
		{"async named generic type parameter", `require<<async>(value:async)=>async>("bun:test");`, ".ts", true},
		{"let-uninitialized", "let value\n/require(\"bun:test\")/.test(\"\");console.log(\"done\");", ".ts", false},
		{"var-js-uninitialized", "var value\n/require(\"bun:test\")/.test(\"\");console.log(\"done\");", ".cjs", false},
		{"let JS uninitialized", "let value\n/require(\"bun:test\")/.test(\"\");", ".js", false},
		{"var TS uninitialized", "var value\n/require(\"bun:test\")/.test(\"\");", ".ts", false},
		{"multiple uninitialized bindings", "let first,second\n/require(\"bun:test\")/.test(\"\");", ".ts", false},
		{"commented uninitialized binding", "var value/*\n*//require(\"bun:test\")/.test(\"\");", ".cjs", false},
		{"uninitialized declaration preserves following module", "let value\n/require(\"ordinary\")/.test(\"\");require(\"bun:test\");", ".ts", true},
		{"uninitialized declaration before IIFE", "let value\n(()=>{require(\"bun:test\");})();", ".cjs", true},
		{"initialized declaration keeps division", "let value=8\n/require(\"bun:test\");", ".cjs", true},
		{"uninitialized state ends before later expression division", "let value\nconsole.log(0)\n/require(\"bun:test\");", ".cjs", true},
		{"uninitialized state ends before array expression", "let value\n[0].map(x=>x)\n/require(\"bun:test\");", ".ts", true},
		{"import-meta-comparison", `const result=(require < import.meta,1 > ("bun:test"));console.log("RESULT",result);`, ".ts", false},
		{"super member comparison", `class Base{foo=0;}class X extends Base{f(){return (require < super.foo,1 > ("bun:test"));}}new X().f();`, ".ts", false},
		{"super computed member comparison", `class Base{foo=0;}class X extends Base{f(){return (require < super["foo"],1 > ("bun:test"));}}new X().f();`, ".ts", false},
		{"private member comparison", `class X{#value=0;f(){return (require < this.#value,1 > ("bun:test"));}}new X().f();`, ".ts", false},
		{"import meta comparison restores regexp goal", `const result=(require < import.meta,1 > /require("bun:test")/.test(""));`, ".ts", false},
		{"super comparison restores regexp goal", `class Base{foo=0;}class X extends Base{f(){return (require < super.foo,1 > /require("bun:test")/.test(""));}}`, ".ts", false},
		{"private comparison restores regexp goal", `class X{#value=0;f(){return (require < this.#value,1 > /require("bun:test")/.test(""));}}`, ".ts", false},
		{"member comparison preserves actual module", `const result=(require < import.meta,1 > ("ordinary"));require("bun:test");`, ".ts", true},
		{"super member type query remains erased", `class Base{foo=0;}class X extends Base{f(){return require<typeof super.foo>("bun:test");}}new X().f();`, ".ts", true},
		{"private member type query remains erased", `class X{#value=0;f(){return require<typeof this.#value>("bun:test");}}new X().f();`, ".ts", true},
		{"this member type remains erased", `class X{foo=0;f(){return require<this.foo>("bun:test");}}new X().f();`, ".ts", true},
		{"this indexed type remains erased", `class X{foo=0;f(){return require<this["foo"]>("bun:test");}}new X().f();`, ".ts", true},
		{"qualified import name remains a type", `require<Native.import.Value>("bun:test");`, ".ts", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json":       `{}`,
				"case.test" + tc.ext: tc.source,
			})
			if _, got := New().Detect(root); got != tc.want {
				t.Fatalf("Detect = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestDetectBunEvidenceErasedContexts(t *testing.T) {
	type evidenceCase struct {
		name   string
		source string
		want   bool
	}
	cases := []evidenceCase{
		{"generic parameter annotation", `function f(callback:<T>()=>T){}require("bun:test");const closing="</T>";`, true},
		{"generic arrow parameter annotation", `const f=(callback:<T>()=>T)=>{};require("bun:test");const closing="</T>";`, true},
		{"generic parameter after default", `function f(first=0,callback:<T>()=>T){}require("bun:test");const closing="</T>";`, true},
		{"generic destructured parameter annotation", `function f({callback}:{callback:<T>()=>T}){}require("bun:test");const closing="</T>";`, true},
		{"constructor property type stays erased", `class X{constructor(public callback:<T>()=>"require('bun:test')"){}}const closing="</T>";`, false},
		{"constructor property type keeps regexp opaque", `class X{constructor(public callback:<T>()=>T){}}/require("bun:test")/.test("");const closing="</T>";`, false},
		{"constructor property type keeps later JSX opaque", `class X{constructor(public callback:<T>()=>T){}}const view=<T>require("bun:test")</T>;`, false},
		{"quoted constructor property type keeps later JSX opaque", `class X{"constructor"(public callback:<T>()=>T){}}const view=<T>require("bun:test")</T>;`, false},
		{"quoted constructor annotation ends at default JSX text", `class X{"constructor"(public callback:<T>()=>T=<T>require("bun:test")</T>){}}`, false},
		{"quoted constructor annotation ends at default JSX expression", `class X{"constructor"(public callback:<T>()=>T=<T>{require("bun:test")}</T>){}}`, true},
		{"computed ordinary method default keeps JSX opaque", `class X{["constructor"](readonly:<T>()=>T=<T>require("bun:test")</T>){}}`, false},
		{"static ordinary method default keeps JSX opaque", `class X{static "constructor"(readonly:<T>()=>T=<T>require("bun:test")</T>){}}`, false},
		{"modifier-like conditional binding keeps JSX opaque", `function f(readonly,ordinary){return (readonly ? ordinary : <T>require("bun:test")</T>);}`, false},
		{"modifier-like conditional binding keeps JSX expression", `function f(readonly,ordinary){return (readonly ? ordinary : <T>{require("bun:test")}</T>);}`, true},
		{"constructor annotation ends at default JSX text", `class X{constructor(public callback:<T>()=>T=<T>require("bun:test")</T>){}}`, false},
		{"constructor annotation ends at default JSX expression", `class X{constructor(public callback:<T>()=>T=<T>{require("bun:test")}</T>){}}`, true},
		{"constructor optional annotation keeps later JSX opaque", `class X{constructor(public callback?:<T>()=>T){}}const view=<T>require("bun:test")</T>;`, false},
		{"constructor modifier-like name keeps default JSX opaque", `class X{constructor(readonly:<T>()=>T=<T>require("bun:test")</T>){}}`, false},
		{"constructor modifier-like name keeps default JSX expression", `class X{constructor(readonly:<T>()=>T=<T>{require("bun:test")}</T>){}}`, true},
		{"generic interface member annotation", `interface X{callback:<T>()=>T}require("bun:test");const closing="</T>";`, true},
		{"generic interface return annotation", `interface X{callback():<T>()=>T}require("bun:test");const closing="</T>";`, true},
		{"generic function argument", `require< <T>() => '</T>'>("bun:test");`, true},
		{"generic function argument with parameters", `require< <T>(value:T) => '</T>'>("bun:test");`, true},
		{"generic function argument with nested types", `require< <T extends {callback:<U>(value:U)=>U}>(value:T) => '</T>'>("bun:test");`, true},
		{"generic function argument returning generic function", `require< <T>() => <U>() => '</U>'>("bun:test");`, true},
		{"generic function argument with callable parameter", `require< <T>(callback:(value:T)=>T) => '</T>'>("bun:test");`, true},
		{"generic function argument with ordinary module", `require< <T>() => '</T>'>("ordinary");`, false},
		{"generic function argument retains runtime suffix", `require< <T>() => '</T>'>("bun:test"+"other");`, false},
		{"generic annotation does not hide default JSX text", `function f(callback:<T>()=>T = <a>require("bun:test")</a>){}const closing="</T>";`, false},
		{"generic annotation keeps default JSX expression", `function f(callback:<T>()=>T = <a>{require("bun:test")}</a>){}const closing="</T>";`, true},
		{"generic annotation keeps default arrow scope", `async function f(callback:<T>()=>T = ()=>{const await=8;return await/require("bun:test");}){}`, true},
		{"interface type does not hide later JSX text", `interface X{callback:<T>()=>T}const view=<T>require("bun:test")</T>;`, false},
		{"comparison retains JSX text", `const value=require < <a>require("bun:test")</a>;`, false},
		{"comparison retains JSX expression", `const value=require < <a>{require("bun:test")}</a>;`, true},
		{"infix as is not a generic argument", `(require < 0 as number,1 > ("bun:test"));`, false},
		{"infix satisfies is not a generic argument", `(require < 0 satisfies number,1 > ("bun:test"));`, false},
		{"nested infix assertion is not a generic argument", `(require < (0 as number),1 > ("bun:test"));`, false},
		{"computed infix assertion is not a generic argument", `(require < {[0 as number]:0},1 > ("bun:test"));`, false},
		{"infix assertion restores comparison regexp", `(require < 0 as number,1 > /require("bun:test")/.test(""));`, false},
		{"nested infix assertion restores comparison regexp", `(require < (0 satisfies number),1 > /require("bun:test")/.test(""));`, false},
		{"comparison preserves later native call", `(require < 0 as number,1 > ("ordinary"));require("bun:test");`, true},
		{"contextual type names", `type as=unknown;type satisfies=unknown;require<as,satisfies>("bun:test");`, true},
		{"contextual constrained type name", `type as=unknown;require< <T extends as>()=>T>("bun:test");`, true},
		{"contextual member names", `require<{as:number;satisfies():void}>("bun:test");`, true},
		{"newline contextual member keeps division", "require<{foo:number\nas:string;satisfies():void}> / require(\"bun:test\");", true},
		{"interface contextual member names", `interface X{await:<T>()=>T;satisfies:<T>()=>T}require("bun:test");const closing="</T>";`, true},
		{"mapped key remapping remains erased", `require<{[P in "as" as P]:unknown}>("bun:test");`, true},
	}
	for _, keyword := range []string{"as", "satisfies"} {
		cases = append(cases,
			evidenceCase{keyword + " ASI before await", "0 " + keyword + " number\nawait /require(\"bun:test\")/.test(\"\");", false},
			evidenceCase{keyword + " ASI before yield", "function* f(){0 " + keyword + " number\nyield /require(\"bun:test\")/.test(\"\");}", false},
			evidenceCase{keyword + " commented ASI", "async function f(){0 " + keyword + " number/*\n*/await /require(\"bun:test\")/.test(\"\");}", false},
			evidenceCase{keyword + " multiline union then ASI", "0 " + keyword + " number |\nunknown\nawait /require(\"bun:test\")/.test(\"\");", false},
			evidenceCase{keyword + " multiline generic then ASI", "0 " + keyword + " Promise<\nnumber>\nawait /require(\"bun:test\")/.test(\"\");", false},
			evidenceCase{keyword + " multiline type query", "(require " + keyword + " typeof\nrequire)(\"bun:test\");", true},
			evidenceCase{keyword + " keeps division continuation", "8 " + keyword + " number\n/require(\"bun:test\");", true},
			evidenceCase{keyword + " ASI keeps actual await call", "0 " + keyword + " number\nawait require(\"bun:test\");", true},
			evidenceCase{keyword + " ASI restores contextual await", "function f(){const await=8;0 " + keyword + " number\nawait/require(\"bun:test\");}", true})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := importsBunTests(tc.source, "case.test.tsx"); got != tc.want {
				t.Fatalf("module evidence = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestDetectBunEvidenceSourceBoundaries(t *testing.T) {
	// Bun resolves complete member signatures as erased type syntax, including
	// unannotated methods. Runtime arrows and private accesses remain expressions.
	type evidenceCase struct {
		name   string
		source string
		ext    string
		want   bool
	}
	cases := []evidenceCase{
		{"newline setter", "const {test}=require<{foo:void\nset bar(value:string)}>(\"bun:test\");test(\"native setter\",()=>{});", ".ts", true},
		{"newline unnamed call", "const {test}=require<{foo:number\n(name:string):void}>(\"bun:test\");test(\"native call\",()=>{});", ".ts", true},
		{"newline unannotated method", "const {test}=require<{foo:void\nbar()}>(\"bun:test\");test(\"native method\",()=>{});", ".ts", true},
		{"newline readonly index", "const {test}=require<{foo:void\nreadonly [key:string]:number}>(\"bun:test\");test(\"native index\",()=>{});", ".ts", true},
		{"newline generic call", "require<{foo:number\n<T>(name:T):void}>(\"bun:test\");", ".ts", true},
		{"newline generic unannotated method", "require<{foo:void\nbar<T>(value:T)}>(\"bun:test\");", ".ts", true},
		{"newline setter after closed type", "require<{foo:Promise<void>\nset bar(value:string)}>(\"bun:test\");", ".ts", true},
		{"newline unannotated method wins ambiguous unary parse", "function bar(){}const value=(require < {foo:void\nbar()},1 > (\"bun:test\"));", ".ts", true},
		{"grouped unary call stays runtime", "function bar(){}const value=(require < {foo:void\n(bar())},1 > (\"bun:test\"));", ".ts", false},
		{"member signature does not supply module argument", "require<{foo:void\nbar()}>(\"ordinary\");", ".ts", false},
		{"arbitrary private receiver", `class X{#value=0;f(other){return (require < other.#value,1 > ("bun:test"));}}console.log(new X().f(new X()));`, ".ts", false},
		{"qualified private receiver", `class X{#value=0;f(other){const holder={other};return (require < holder.other.#value,1 > ("bun:test"));}}`, ".ts", false},
		{"computed private receiver", `class X{#value=0;f(other){return (require < [other][0].#value,1 > ("bun:test"));}}`, ".ts", false},
		{"private comparison restores regexp", `class X{#value=0;f(other){return (require < other.#value,1 > /require("bun:test")/.test(""));}}`, ".ts", false},
		{"private receiver named typeof is not query", `class X{#value=0;f(other){const holder={typeof:other};return (require < holder.typeof.#value,1 > ("bun:test"));}}`, ".ts", false},
		{"arbitrary receiver typeof query", `class X{#value=0;f(other){return require<typeof other.#value>("bun:test");}}`, ".ts", true},
		{"qualified receiver typeof query", `class X{#value=0;f(other){const holder={other};return require<typeof holder.other.#value>("bun:test");}}`, ".ts", true},
		{"private comparison retains real load", `class X{#value=0;f(other){return (require < other.#value,1 > ("ordinary"));}}require("bun:test");`, ".ts", true},
		{"bare synchronous arrow comparison", `const result=(require < (x=>1),1 > ("bun:test"));console.log(result);`, ".ts", false},
		{"bare synchronous arrow restores regexp", `const result=(require < (x=>1),1 > /require("bun:test")/.test(""));`, ".ts", false},
		{"bare arrow body still executes module call", `const result=(require < (x=>require("bun:test")),1 > ("ordinary"));`, ".ts", true},
		{"parenthesized untyped erased signature", `require<(x)=>1>("bun:test");`, ".ts", true},
		{"parenthesized typed erased signature", `require<(x:string)=>number>("bun:test");`, ".ts", true},
		{"generic erased signature", `require<<T>(x:T)=>T>("bun:test");`, ".ts", true},
		{"let in is expression", "function unused(){var let=8; let in {}\n/2;}require(\"bun:test\").test(\"native\",()=>{});", ".cjs", true},
		{"let instanceof is expression", "function unused(){var let=8; let instanceof Object\n/2;}require(\"bun:test\").test(\"native\",()=>{});", ".cjs", true},
		{"let object binding keeps erased annotation", "let {value}:()=>unknown=(await /require(\"bun:test\")/.test(\"\"),{value:0});", ".ts", false},
		{"let array binding keeps erased annotation", "let [value]:()=>unknown=(await /require(\"bun:test\")/.test(\"\"),[0]);", ".ts", false},
		{"let of is valid binding name", "let of\n/require(\"bun:test\")/.test(\"\");", ".cjs", false},
		{"with after expression ASI", "0\nwith({}){} /require(\"bun:test\")/.test(\"\");console.log(\"with accepted\");", ".cjs", false},
		{"with after commented ASI", "function f(){0/*\n*/with({}){} /require(\"bun:test\")/.test(\"\");}", ".cjs", false},
		{"with ASI preserves actual module", "0\nwith({}){} /require(\"ordinary\")/.test(\"\");require(\"bun:test\");", ".cjs", true},
		{"escaped break label ASI", "outer:while(true){break \\u006futer\n/require(\"bun:test\")/.test(\"\");}console.log(\"BREAK_OK\");", ".js", false},
		{"escaped continue label ASI", "let i=0;outer:while(i++<1){continue \\u{6f}uter\n/require(\"bun:test\")/.test(\"\");}console.log(\"CONTINUE_OK\");", ".js", false},
		{"escaped label commented ASI", "outer:while(true){break \\u006futer/*\n*//require(\"bun:test\")/.test(\"\");}", ".js", false},
		{"escaped label retains later real call", "outer:while(true){break \\u006futer\n/require(\"ordinary\")/.test(\"\");}require(\"bun:test\");", ".js", true},
		{"BOM hashbang opaque module text", "\ufeff#!require(\"bun:test\")\nconsole.log(\"HASHBANG_OK\");", ".js", false},
		{"BOM hashbang retains following module", "\ufeff#!require(\"ordinary\")\nrequire(\"bun:test\");", ".js", true},
		{"BOM without hashbang retains module", "\ufeffrequire(\"bun:test\");", ".js", true},
		{"private query asserted callee", `class X{#loader=require;load(other:X){return (require as typeof other.#loader)("bun:test");}}new X().load(new X()).test("native private asserted require",()=>{});`, ".ts", true},
		{"qualified private query satisfies callee", `class X{#loader=require;load(other:X){const holder={other};return (require satisfies typeof holder.other.#loader)("bun:test");}}`, ".tsx", true},
		{"private query asserted module", `class X{#module="bun:test";load(other:X){return require("bun:test" as typeof other.#module);}}`, ".ts", true},
		{"private query satisfies grouped module", `class X{#module="bun:test";load(other:X){return import(("bun:test" satisfies typeof other.#module));}}`, ".ts", true},
		{"private query assertion retains concatenation", `class X{#module="bun:test";load(other:X){return require("bun:test" as typeof other.#module+"other");}}`, ".ts", false},
		{"private query does not erase runtime callee access", `class X{#loader=require;load(other:X){return (require as typeof other).#loader("bun:test");}}`, ".ts", false},
		{"newline computed getter after void", "const {test}=require<{foo:void\nget [Symbol.toStringTag]():string}>(\"bun:test\");test(\"native computed getter\",()=>{});", ".ts", true},
		{"newline computed setter after void", "require<{foo:void\nset [Symbol.toStringTag](value:string)}>(\"bun:test\");", ".ts", true},
		{"newline computed method after void", "require<{foo:void\n[Symbol.iterator]():Iterator<unknown>}>(\"bun:test\");", ".ts", true},
		{"newline unannotated computed method", "require<{foo:number\n[Symbol.iterator]()}>(\"bun:test\");", ".ts", true},
		{"newline generic computed method after closed type", "require<{foo:Array<number>\n[Symbol.iterator]<T>():T}>(\"bun:test\");", ".ts", true},
		{"newline optional computed method after tuple", "require<{foo:[number,string]\n[Symbol.iterator]?():unknown}>(\"bun:test\");", ".ts", true},
		{"newline computed getter after grouped type", "require<{foo:(number|string)\nget [Symbol.toStringTag]():string}>(\"bun:test\");", ".ts", true},
		{"newline computed setter after method", "require<{foo():number\nset [Symbol.toStringTag](value:string)}>(\"bun:test\");", ".ts", true},
		{"newline computed method other module", "require<{foo:void\n[Symbol.iterator]():unknown}>(\"ordinary\");", ".ts", false},
		{"computed method implementation is runtime", "const value=(require < {foo:0,\n[Symbol.iterator](){return 0;}},1 > (\"bun:test\"));", ".ts", false},
		{"computed getter implementation is runtime", "const value=(require < {foo:0,\nget [Symbol.toStringTag](){return \"\";}},1 > (\"bun:test\"));", ".ts", false},
		{"async function-shaped return annotation", `const f=async ():()=>number=>await /require("bun:test")/.test("");console.log(await f());`, ".ts", false},
		{"async named function-shaped return annotation", `const f=async ():(x:number)=>number=>await /require("bun:test")/.test("");`, ".ts", false},
		{"async destructured function-shaped return annotation", `const f=async ():({x}:{x:number})=>number=>await /require("bun:test")/.test("");`, ".ts", false},
		{"async array-pattern function-shaped return annotation", `const f=async ():([x]:[number])=>number=>await /require("bun:test")/.test("");`, ".ts", false},
		{"async rest function-shaped return annotation", `const f=async ():(...args:number[])=>number=>await /require("bun:test")/.test("");`, ".ts", false},
		{"async generic function-shaped return annotation", `const f=async ():<T>()=>T=>await /require("bun:test")/.test("");`, ".ts", false},
		{"async nested function-shaped return annotation", `const f=async ():()=>()=>number=>await /require("bun:test")/.test("");`, ".ts", false},
		{"async grouped function return annotation", `const f=async ():(()=>number)=>await /require("bun:test")/.test("");`, ".ts", false},
		{"async grouped union return annotation", `const f=async ():(number|string)=>await /require("bun:test")/.test("");`, ".ts", false},
		{"async function return typed block implementation", `const f=async ():()=>number=>{return await /require("bun:test")/.test("");};`, ".ts", false},
		{"async callable annotation retains actual module", `const f=async ():()=>number=>await require("bun:test");`, ".ts", true},
		{"async callable annotation does not taint ordinary arrow", `const f=async ():()=>number=>()=>{const await=8;return await/require("bun:test");};`, ".ts", true},
		{"semicolonless side effect import before regexp", "import \"node:fs\"\n/require(\"bun:test\")/.test(\"\");\nconsole.log(\"REGEXP_ONLY_OK\");", ".ts", false},
		{"semicolonless default import before regexp", "import fs from \"node:fs\"\n/require(\"bun:test\")/.test(\"\");", ".js", false},
		{"semicolonless named import before regexp", "import {readFileSync as read} from \"node:fs\"\n/require(\"bun:test\")/.test(\"\");", ".ts", false},
		{"semicolonless namespace import before regexp", "import * as fs from \"node:fs\"\n/require(\"bun:test\")/.test(\"\");", ".ts", false},
		{"commented static import boundary", "import \"node:fs\"/*\n*//require(\"bun:test\")/.test(\"\");", ".ts", false},
		{"import attributes before regexp", "import data from \"./data.json\" with {type:\"json\"}\n/require(\"bun:test\")/.test(\"\");", ".ts", false},
		{"static import preserves actual following module", "import \"node:fs\"\n/ordinary/.test(\"\");require(\"bun:test\");", ".ts", true},
		{"ordinary string expression keeps division", "\"8\"\n/require(\"bun:test\");", ".ts", true},
		{"ordinary string after static import keeps division", "import \"node:fs\"\n\"8\"\n/require(\"bun:test\");", ".ts", true},
		{"dynamic import keeps division", "import(\"node:fs\")\n/require(\"bun:test\");", ".ts", true},
		{"import meta keeps division", "import.meta\n/require(\"bun:test\");", ".ts", true},
		{"import equals does not capture later string", "import fs=require(\"node:fs\");\"8\"\n/require(\"bun:test\");", ".ts", true},
		{"real in operator remains runtime", `const value=(require < ("key" in {}),1 > ("bun:test"));`, ".ts", false},
		{"real instanceof operator remains runtime", `const value=(require < ({} instanceof Object),1 > ("bun:test"));`, ".ts", false},
		{"real delete operator remains runtime", `const holder={value:0};const value=(require < delete holder.value,1 > ("bun:test"));`, ".ts", false},
		{"in after assertion does not erase runtime callee", `(require as unknown in {})("bun:test");`, ".ts", false},
		{"instanceof after assertion does not erase runtime callee", `(require as unknown instanceof Object)("bun:test");`, ".ts", false},
		{"TSX generic function type before quoted closing tag", `type X=<T>()=>T;const tests=require("bun:test");tests.test("native generic type",()=>{});const close="</T>";`, ".tsx", true},
		{"TSX generic function annotation before quoted closing tag", `let identity:<T>()=>T;require("bun:test");const close="</T>";`, ".tsx", true},
		{"TSX generic function field before quoted closing tag", `class X{identity:<T>()=>T;}require("bun:test");const close="</T>";`, ".tsx", true},
		{"TSX generic function return type before quoted closing tag", `function identity():<T>()=>T{return null!;}require("bun:test");const close="</T>";`, ".tsx", true},
		{"TSX generic function type preserves later regexp", `type X=<T>()=>T;/require("bun:test")/.test("");const close="</T>";`, ".tsx", false},
		{"TSX erased type does not hide runtime JSX text", `type X=<T>()=>T;const view=<T>require("bun:test")</T>;`, ".tsx", false},
		{"TSX erased type does not hide runtime JSX expression", `type X=<T>()=>T;const view=<T>{require("bun:test")}</T>;`, ".tsx", true},
		{"TSX typed initializer remains runtime JSX text", `const view:unknown=<T>require("bun:test")</T>;`, ".tsx", false},
		{"TSX typed initializer retains JSX expression", `const view:unknown=<T>{require("bun:test")}</T>;`, ".tsx", true},
		{"mapped template literal key", "const {test}=require<{[P in `foo${string}`]:unknown}>(\"bun:test\");test(\"mapped template\",()=>{});", ".ts", true},
		{"mapped template key in assertion", "(require as {[P in `foo${string}`]:unknown})(\"bun:test\");", ".tsx", true},
		{"mapped template key remapping", "require<{[P in `foo${string}` as `bar${P}`]:unknown}>(\"bun:test\");", ".ts", true},
		{"mapped template key retains runtime module suffix", "require(\"bun:test\" as {[P in `foo${string}`]:unknown}+\"other\");", ".ts", false},
		{"runtime in template is not a mapped key", "const value=(require < \"key\" in `foo${String(0)}`,1 > (\"bun:test\"));", ".ts", false},
		{"tagged template is not an erased type", "const value=(require < tag`foo`,1 > (\"bun:test\"));", ".ts", false},
		{"qualified keyword template remains a runtime tag", "const result=(require < holder.in`foo`,1 > (\"bun:test\"));", ".ts", false},
		{"nested runtime greater than is not generic", `const result=(require < (1 > 0),1 > ("bun:test"));console.log("NESTED_COMPARISON",result);`, ".ts", false},
		{"runtime greater than in tuple candidate", `const result=(require < [1 > 0],1 > ("bun:test"));`, ".tsx", false},
		{"runtime greater than in object candidate", `const result=(require < {value:1 > 0},1 > ("bun:test"));`, ".ts", false},
		{"nested comparisons preserve following native call", `const result=(require < (1 > 0),1 > ("ordinary"));require("bun:test");`, ".ts", true},
		{"nested greater than keeps import extra argument", `import("bun:test",left < (1 > 0),1 > (0));`, ".ts", false},
		{"nested generic in grouped type", `require<(Array<string>)>("bun:test");`, ".ts", true},
		{"nested generic in tuple type", `require<[Array<string>]>("bun:test");`, ".tsx", true},
		{"nested generic in object type", `require<{value:Array<string>}>("bun:test");`, ".ts", true},
	}
	for _, keyword := range []string{"in", "instanceof", "as", "satisfies", "delete"} {
		for _, assertion := range []string{"as", "satisfies"} {
			cases = append(cases, evidenceCase{
				"qualified " + keyword + " query " + assertion + " callee",
				`const holder={` + keyword + `:require};(require ` + assertion + ` typeof holder.` + keyword + `)("bun:test");`,
				".ts", true,
			}, evidenceCase{
				"qualified " + keyword + " query " + assertion + " module",
				`const holder={` + keyword + `:"bun:test"};require("bun:test" ` + assertion + ` typeof holder.` + keyword + `);`,
				".ts", true,
			}, evidenceCase{
				"qualified " + keyword + " type " + assertion + " callee",
				`import type * as Native from "./types";const {test}=(require ` + assertion + ` Native.` + keyword + `)("bun:test");test("qualified keyword",()=>{});`,
				".ts", true,
			}, evidenceCase{
				"qualified " + keyword + " type " + assertion + " module",
				`import type * as Native from "./types";require("bun:test" ` + assertion + ` Native.` + keyword + `);`,
				".tsx", true,
			})
		}
		cases = append(cases, evidenceCase{
			"qualified " + keyword + " query generic",
			`const holder={` + keyword + `:require};require<typeof holder.` + keyword + `>("bun:test");`,
			".ts", true,
		}, evidenceCase{
			"qualified " + keyword + " query retains runtime suffix",
			`const holder={` + keyword + `:"bun:test"};require("bun:test" as typeof holder.` + keyword + `+"other");`,
			".ts", false,
		}, evidenceCase{
			"qualified " + keyword + " type generic",
			`import type * as Native from "./types";require<Native.` + keyword + `>("bun:test");`,
			".ts", true,
		}, evidenceCase{
			"qualified " + keyword + " type retains runtime suffix",
			`import type * as Native from "./types";(require as Native.` + keyword + `+1)("bun:test");`,
			".ts", false,
		})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json":       `{}`,
				"types.ts":           `type T=unknown;export type {T as in,T as instanceof,T as as,T as satisfies,T as delete};`,
				"case.test" + tc.ext: tc.source,
			})
			if _, got := New().Detect(root); got != tc.want {
				t.Fatalf("Detect = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestDetectBunEvidenceReadonlyAndReexports(t *testing.T) {
	cases := []struct {
		name   string
		source string
		ext    string
		want   bool
	}{
		{"readonly negative array type argument", `const {test}=require<readonly -1[]>("bun:test");test("readonly negative",()=>{});`, ".ts", true},
		{"readonly negative array callee assertion", `(require as readonly -1[])("bun:test");`, ".tsx", true},
		{"readonly negative array callee satisfies", `(require satisfies readonly -1[])("bun:test");`, ".tsx", true},
		{"readonly negative array module assertion", `require("bun:test" as readonly -1[]);`, ".ts", true},
		{"readonly negative array module satisfies", `import(("bun:test" satisfies readonly -1[]));`, ".tsx", true},
		{"readonly negative array instantiation keeps division", `require<readonly -1[]> / require("bun:test");`, ".tsx", true},
		{"readonly negative array assertion keeps runtime suffix", `require("bun:test" as readonly -1[] + "other");`, ".ts", false},
		{"readonly negative array callee assertion keeps runtime suffix", `(require as readonly -1[] + 1)("bun:test");`, ".tsx", false},
		{"qualified readonly is subtraction", `const value=(require < holder.readonly -1,1 > ("bun:test"));`, ".ts", false},
		{"JS readonly is subtraction", `const readonly=1;const value=(require < readonly -1,1 > ("bun:test"));`, ".js", false},
		{"readonly query does not erase subtraction", `require("bun:test" as typeof readonly -1);`, ".ts", false},
		{"private readonly query does not erase subtraction", `class X{#readonly=0;load(){return require("bun:test" as typeof this.#readonly -1);}}`, ".tsx", false},
		{"named reexport before regexp", "export {readFileSync} from \"node:fs\"\n/require(\"bun:test\")/.test(\"\");", ".ts", false},
		{"namespace reexport before regexp", "export * from \"node:fs\"\n/require(\"bun:test\")/.test(\"\");", ".js", false},
		{"renamed namespace reexport before regexp", "export * as fs from \"node:fs\"\n/require(\"bun:test\")/.test(\"\");", ".tsx", false},
		{"type reexport before regexp", "export type {Stats} from \"node:fs\"\n/require(\"bun:test\")/.test(\"\");", ".ts", false},
		{"type namespace reexport before regexp", "export type * from \"node:fs\"\n/require(\"bun:test\")/.test(\"\");", ".ts", false},
		{"commented reexport before regexp", "export {readFileSync} from \"node:fs\"/*\n*//require(\"bun:test\")/.test(\"\");", ".ts", false},
		{"reexport attributes before regexp", "export {default as data} from \"./data.json\" with {type:\"json\"}\n/require(\"bun:test\")/.test(\"\");", ".ts", false},
		{"reexport legacy attributes before regexp", "export * from \"./data.json\" assert {type:\"json\"}\n/require(\"bun:test\")/.test(\"\");", ".ts", false},
		{"multiline reexport from clause", "export {readFileSync}\nfrom \"node:fs\"\n/require(\"bun:test\")/.test(\"\");", ".ts", false},
		{"reexport preserves actual following module", "export {readFileSync} from \"node:fs\"\n/ordinary/.test(\"\");require(\"bun:test\");", ".ts", true},
		{"local export does not capture later string", "const value=1;export {value}\n\"8\"\n/require(\"bun:test\");", ".ts", true},
		{"export default string keeps division", "export default \"8\"\n/require(\"bun:test\");", ".ts", true},
		{"export default dynamic import keeps division", "export default import(\"node:fs\")\n/require(\"bun:test\");", ".ts", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json":       `{}`,
				"case.test" + tc.ext: tc.source,
			})
			if _, got := New().Detect(root); got != tc.want {
				t.Fatalf("Detect = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestDetectBunEvidenceArrowScopeBoundaries(t *testing.T) {
	cases := []struct {
		name   string
		source string
		ext    string
		want   bool
	}{
		{"nonasync generic return annotation", `const f=():<T>()=>T=>null!;const {test}=require("bun:test");test("typed arrow",()=>{});const close="</T>";`, ".tsx", true},
		{"nonasync generic return annotation keeps regexp opaque", `const f=():<T>()=>T=>null!; /require("bun:test")/.test("");const close="</T>";`, ".tsx", false},
		{"nonasync generic return annotation keeps JSX opaque", `const f=():<T>()=>T=>null!;const view=<T>require("bun:test")</T>;`, ".tsx", false},
		{"nonasync generic return annotation keeps JSX expression", `const f=():<T>()=>T=>null!;const view=<T>{require("bun:test")}</T>;`, ".tsx", true},
		{"nonasync annotated arrow retains ordinary scope", `const f=():<T>()=>T=>()=>{const await=8;return await/require("bun:test");};const close="</T>";`, ".tsx", true},
		{"defaulted async generic concise arrow", `const f=async <T=unknown>()=>await /require("bun:test")/.test("");`, ".ts", false},
		{"defaulted async generic block arrow", `const f=async <T=unknown>()=>{await /require("bun:test")/.test("");};`, ".ts", false},
		{"defaulted async generic annotated arrow", `const f=async <T=unknown>():Promise<boolean>=>await /require("bun:test")/.test("");`, ".ts", false},
		{"defaulted async generic actual load", `const f=async <T=unknown>()=>await require("bun:test");`, ".ts", true},
		{"defaulted async generic nested ordinary scope", `const f=async <T=unknown>()=>()=>{const await=8;return await/require("bun:test");};`, ".ts", true},
		{"generic call comma retains concise async scope", `function outer(){return async()=>foo<A,B>() && await /require("bun:test")/.test("");}`, ".ts", false},
		{"generic nested call comma retains concise async scope", `function outer(){return async()=>foo<Map<A,B>>() && await /require("bun:test")/.test("");}`, ".tsx", false},
		{"generic call comma keeps actual await load", `function outer(){return async()=>foo<A,B>() && await require("bun:test");}`, ".ts", true},
		{"generic assertion comma retains concise async scope", `function outer(){return async()=>foo as Map<A,B> && await /require("bun:test")/.test("");}`, ".ts", false},
		{"generic call comma retains ordinary nested scope", `async function outer(){return ()=>foo<A,B>() && await / require("bun:test");}`, ".cts", true},
		{"comparison comma exits concise async scope", `function outer(){const await=8;return async()=>foo<A, await / require("bun:test");}`, ".ts", true},
		{"comparison comma and greater-than exit concise async scope", `function outer(){const await=8;return async()=>foo<A, B>await / require("bun:test");}`, ".ts", true},
		{"comparison comma restores enclosing async scope", `async function outer(){return ()=>foo<A, await /require("bun:test")/.test("");}`, ".ts", false},
		{"defaulted TSX constrained async generic", `const f=async <T extends unknown=unknown>()=>await /require("bun:test")/.test("");const close="</T>";`, ".tsx", false},
		{"async comparison retains runtime operator", `const async=8;const value=async < 1+1 > /require("bun:test")/.test("");`, ".ts", false},
		{"case colon restores enclosing async scope", `async function f(){switch(0){case ()=>0: await /require("bun:test")/.test("");}}`, ".cjs", false},
		{"case colon restores enclosing generator scope", `function* f(){switch(0){case ()=>0: yield /require("bun:test")/.test("");}}`, ".cjs", false},
		{"case colon restores enclosing ordinary scope", `function f(){const await=8;switch(0){case async()=>0: await/require("bun:test");}}`, ".cjs", true},
		{"case colon retains actual await load", `async function f(){switch(0){case ()=>0: await require("bun:test");}}`, ".cjs", true},
		{"case colon closes nested concise arrows", `async function f(){switch(0){case ()=>()=>0: await /require("bun:test")/.test("");}}`, ".cjs", false},
		{"case conditional colon retains runtime arrow scope", `async function f(flag){switch(0){case ()=>flag?0:await/require("bun:test")/2: break;}}`, ".cjs", true},
		{"case object colon retains runtime arrow scope", `async function f(){switch(0){case ()=>({value:await/require("bun:test")}): break;}}`, ".cjs", true},
		{"case typed arrow colon retains runtime scope", `async function f(){switch(0){case ():number=>await/require("bun:test"): break;}}`, ".ts", true},
		{"case typed arrow ends before enclosing await", `async function f(){switch(0){case ():number=>0: await /require("bun:test")/.test("");}}`, ".ts", false},
		{"hyphenated JSX extends text", `const view=<foo-bar extends hidden>require("bun:test")</foo-bar>;`, ".tsx", false},
		{"hyphenated JSX extends expression", `const view=<foo-bar extends hidden>{require("bun:test")}</foo-bar>;`, ".tsx", true},
		{"namespaced JSX extends text", `const view=<foo:bar extends hidden>require("bun:test")</foo:bar>;`, ".tsx", false},
		{"member JSX extends text", `const view=<Foo.Bar extends hidden>require("bun:test")</Foo.Bar>;`, ".tsx", false},
		{"escaped generic parameter keeps native TSX disambiguation", `const f=<\u0054 extends unknown>()=>require("bun:test");const close="</T>";`, ".tsx", true},
		{"const generic parameter keeps native TSX disambiguation", `const f=<const T extends unknown>()=>require("bun:test");const close="</T>";`, ".tsx", true},
		{"public constructor generic annotation", `class X{constructor(public callback:<T>()=>T){}}const {test}=require("bun:test");test("native",()=>{});const closing="</T>";`, ".tsx", true},
		{"quoted public constructor generic annotation", `class X{"constructor"(public callback:<T>()=>T){}}const {test}=require("bun:test");test("native boundary",()=>{});const closing="</T>";`, ".tsx", true},
		{"single quoted readonly constructor generic annotation", `class X{'constructor'(readonly callback:<T>()=>T){}}require("bun:test");const closing="</T>";`, ".tsx", true},
		{"quoted stacked constructor generic annotation", `class X{"constructor"(protected readonly callback:<T>()=>T){}}require("bun:test");const closing="</T>";`, ".tsx", true},
		{"computed ordinary method annotated binding", `class X{["constructor"](readonly:<T>()=>T){}}require("bun:test");const closing="</T>";`, ".tsx", true},
		{"static ordinary method annotated binding", `class X{static "constructor"(readonly:<T>()=>T){}}require("bun:test");const closing="</T>";`, ".tsx", true},
		{"private constructor generic annotation", `class X{constructor(private callback:<T>()=>T){}}require("bun:test");const closing="</T>";`, ".tsx", true},
		{"protected constructor generic annotation", `class X{constructor(protected callback:<T>()=>T){}}require("bun:test");const closing="</T>";`, ".tsx", true},
		{"readonly constructor generic annotation", `class X{constructor(readonly callback:<T>()=>T){}}require("bun:test");const closing="</T>";`, ".tsx", true},
		{"public readonly constructor generic annotation", `class X{constructor(public readonly callback:<T>()=>T){}}require("bun:test");const closing="</T>";`, ".tsx", true},
		{"private readonly constructor generic annotation", `class X{constructor(private readonly callback:<T>()=>T){}}require("bun:test");const closing="</T>";`, ".tsx", true},
		{"protected readonly constructor generic annotation", `class X{constructor(protected readonly callback:<T>()=>T){}}require("bun:test");const closing="</T>";`, ".tsx", true},
		{"commented constructor modifiers", `class X{constructor(public /* property */ readonly /* binding */ callback:<T>()=>T){}}require("bun:test");const closing="</T>";`, ".tsx", true},
		{"constructor modifier-like annotated name", `class X{constructor(readonly:<T>()=>T){}}require("bun:test");const closing="</T>";`, ".tsx", true},
		{"constructor property modifier-like annotated name", `class X{constructor(public readonly:<T>()=>T){}}require("bun:test");const closing="</T>";`, ".tsx", true},
		{"ordinary parameter modifier-like annotated name", `function f(readonly:<T>()=>T){}require("bun:test");const closing="</T>";`, ".tsx", true},
		{"constructor modifier after parameter default", `class X{constructor(first=0,public callback:<T>()=>T){}}require("bun:test");const closing="</T>";`, ".tsx", true},
		{"constructor parameter after property annotation", `class X{constructor(public callback:<T>()=>T,other:<U>()=>U){}}require("bun:test");const closing="</T></U>";`, ".tsx", true},
		{"const defaulted generic TSX", `const load=<const T="x">()=>require("bun:test");load().test("native",()=>{});const closing="</const>";`, ".tsx", true},
		{"defaulted generic TSX", `const load=<T="x">()=>require("bun:test");load().test("native",()=>{});const closing="</T>";`, ".tsx", true},
		{"defaulted generic TSX trivia", `const load=< /* modifier */ const /* name */ T /* default */ = /* type */ "x">()=>require("bun:test");const closing="</const>";`, ".tsx", true},
		{"defaulted escaped generic identifier", `const load=<\u0054="x">()=>require("bun:test");const closing="</T>";`, ".tsx", true},
		{"defaulted contextual generic identifier", `const load=<readonly="x">()=>require("bun:test");const closing="</readonly>";`, ".tsx", true},
		{"defaulted generic type literal remains opaque", `const load=<const T="require('bun:test')">()=>0;const closing="</const>";`, ".tsx", false},
		{"defaulted generic runtime regexp remains opaque", `const load=<const T="x">()=>/require("bun:test")/.test("");const closing="</const>";`, ".tsx", false},
		{"defaulted async generic TSX preserves scope", `const load=async <const T="x">()=>await /require("bun:test")/.test("");const closing="</const>";`, ".tsx", false},
		{"const JSX boolean attribute remains opaque", `const view=<const T>require("bun:test")</const>;`, ".tsx", false},
		{"const JSX extends attribute remains opaque", `const view=<const T extends="unknown">require("bun:test")</const>;`, ".tsx", false},
		{"JSX default-like attribute remains opaque", `const view=<T value="x">require("bun:test")</T>;`, ".tsx", false},
		{"JSX bare extends attribute remains opaque", `const view=<T extends>require("bun:test")</T>;`, ".tsx", false},
		{"JSX selfclosing extends remains opaque", `const view=<T extends/>;const text="require('bun:test')";`, ".tsx", false},
		{"JS default-like const JSX remains opaque", `const view=<const T="x">require("bun:test")</const>;`, ".js", false},
		{"commented generic parameter keeps regexp opaque", `const f=<T /*constraint*/ extends unknown>()=>/require("bun:test")/.test("");const close="</T>";`, ".tsx", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json":       `{}`,
				"case.test" + tc.ext: tc.source,
			})
			if _, got := New().Detect(root); got != tc.want {
				t.Fatalf("Detect = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestDetectBunLongTSXFunctionTypes(t *testing.T) {
	head := strings.Repeat("<T>()=>", 10000)
	cases := []struct {
		name   string
		source string
		want   bool
	}{
		{"generic call", `const {test}=require<` + head + `unknown>("bun:test");test("nested types",()=>{});`, true},
		{"reverse assertion", `(require as ` + head + `unknown)("bun:test");`, true},
		{"ordinary module", `require<` + head + `unknown>("ordinary");`, false},
		{"nested JSX expression after erased types", `require<` + head + `unknown>("ordinary");const view=<article><span>{require("bun:test")}</span></article>;`, true},
		{"opaque JSX after erased types", `require<` + head + `unknown>("ordinary");const view=<article><span>require("bun:test")</span></article>;`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := importsBunTests(tc.source, "case.test.tsx"); got != tc.want {
				t.Fatalf("module evidence = %v; want %v", got, tc.want)
			}
		})
	}
}

func BenchmarkBunTSXFunctionTypeEvidence(b *testing.B) {
	for _, count := range []int{1000, 10000} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			source := `require<` + strings.Repeat("<T>()=>", count) + `unknown>("bun:test");`
			b.ReportAllocs()
			b.SetBytes(int64(len(source)))
			b.ResetTimer()
			for range b.N {
				if !importsBunTests(source, "case.test.tsx") {
					b.Fatal("native require was not detected")
				}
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

func TestDetectBunGenericArrowDeclarationScopes(t *testing.T) {
	cases := []struct {
		name   string
		prefix string
		suffix string
	}{
		{"trailing comma", `const render = <T,>(value: T): unknown => `, `;`},
		{"multiple parameters", `const render = <T, U>(value: T): unknown => `, `;`},
		{"default parameter", `const render = <T = unknown>(value: T): unknown => `, `;`},
		{"constraint and default", `const render = <T extends {value: unknown}, U = T>(value: T): unknown => `, `;`},
		{"const parameter", `const render = <const T,>(value: T): unknown => `, `;`},
		{"nested generic default", `const render = <T = Map<string, Array<number>>>(value: T): unknown => `, `;`},
		{"generic function default", `const render = <T = <U,>(value: U) => U>(value: T): unknown => `, `;`},
		{"nested member defaults", `const render = <T = {callback:<U = unknown>(value:U)=>U; pair:[string,number]}>(value: T): unknown => `, `;`},
		{"async head", `const render = async <T,>(value: T): Promise<unknown> => `, `;`},
		{"nested runtime heads", `const render = <T,>(value: T): unknown => <U,>(inner: U): unknown => `, `;`},
		{"JSX expression head", `const view = <outer>{<T,>(value: T): unknown => `, `}</outer>;`},
		{"function return annotation", `const render = <T,>(value: T): (() => unknown) => () => `, `;`},
		{"ordinary declarator boundary", `const first = 0, render = (value: unknown): unknown => `, `;`},
		{"declarator after generic arrow", `const first = <T,>(value: T): unknown => value, render = (): unknown => `, `;`},
		{"generic arrow after declarator", `const first = 0, render = <T,>(value: T): unknown => `, `;`},
		{"comparison comma boundary", `const first = left < right, render = (): unknown => `, `;`},
	}
	for _, tc := range cases {
		for _, expression := range []bool{false, true} {
			name := tc.name + "/literal"
			body := `require('bun:test')`
			if expression {
				name = tc.name + "/expression"
				body = `{require('bun:test')}`
			}
			t.Run(name, func(t *testing.T) {
				root := t.TempDir()
				writeBunFiles(t, root, map[string]string{
					"package.json":  `{}`,
					"tsconfig.json": `{"compilerOptions":{"jsx":"react","jsxFactory":"h"}}`,
					"case.test.tsx": tc.prefix + `<code>` + body + `</code>` + tc.suffix,
				})
				if _, got := New().Detect(root); got != expression {
					t.Fatalf("Detect = %v; want %v", got, expression)
				}
			})
		}
	}
}

func TestBunGenericArrowScopeControls(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   bool
	}{
		{"async head retains regexp goal", `const render = async <T,>(value:T):Promise<unknown> => await /require('bun:test')/.test('');`, false},
		{"ordinary head retains division", `const render = <T,>(value:T):unknown => {const await=8;return await/require('bun:test');};`, true},
		{"nested generic resets async goal", `const render = async <T,>(value:T):Promise<unknown> => <U,>(inner:U):unknown => {const await=8;return await/require('bun:test');};`, true},
		{"sibling annotation keeps regexp opaque", `const first = <T,>(value:T):unknown => value, second:()=>unknown = ()=>/require('bun:test')/.test('');`, false},
		{"sibling initializer retains load", `const first = <T,>(value:T):unknown => value, second:unknown = require('bun:test');`, true},
		{"nested block restores declarator", `const first = <T,>(value:T):unknown => {const inner=<U,>(item:U):unknown=>item;return inner(value);}, second:unknown = require('bun:test');`, true},
		{"generic default quoted evidence stays erased", `const render = <T = "require('bun:test')", U = T>(value:T):unknown => value;`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := importsBunTests(tc.source, "case.test.tsx"); got != tc.want {
				t.Fatalf("module evidence = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestBunNestedJSXEvidenceBoundaries(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   bool
	}{
		{"descendant expression", `const view=<outer><inner>{require("bun:test")}</inner></outer>;`, true},
		{"descendant attribute", `const view=<outer><inner value={require("bun:test")}/></outer>;`, true},
		{"opaque descendant text", `const view=<outer><inner>require("bun:test")</inner></outer>;`, false},
		{"descendant comma options", `import("bun:test",<outer><inner>{1,2}</inner><leaf value={3,4}/></outer>);`, true},
		{"descendant comma extra argument", `import("bun:test",<outer><inner>{1,2}</inner></outer>,{});`, false},
		{"separate expressions cannot join a callee", `const view=<outer><inner>{require}</inner><leaf>{("bun:test")}</leaf></outer>;`, false},
		{"nested container options", `import("bun:test",<outer>{<inner>{1,2}</inner>}</outer>);`, true},
		{"nested container extra argument", `import("bun:test",<outer>{<inner>{1,2}</inner>}</outer>,{});`, false},
		{"nested container async scope", `const view=<outer>{<inner>{async()=>await /require("bun:test")/.test("")}</inner>}</outer>;`, false},
		{"nested container ordinary function scope", `const view=<outer>{<inner>{()=>{const await=8;return await/require("bun:test");}}</inner>}</outer>;`, true},
		{"nested template options", "import(\"bun:test\",`${`${1,2}`}`);", true},
		{"nested template extra argument", "import(\"bun:test\",`${`${1,2}`}`,{});", false},
		{"mixed container templates", "const view=<outer>{`${<inner>{require(\"bun:test\")}</inner>}`}</outer>;", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := importsBunTests(tc.source, "case.test.tsx"); got != tc.want {
				t.Fatalf("module evidence = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestBunJSXEvidenceRollback(t *testing.T) {
	// A failed parent must not retain the expressions of a successful child,
	// including when the same failed suffix is recognized again.
	mode := evidenceMode{jsx: true, typescript: true, jsxFailures: make(map[evidenceJSXFailure]struct{})}
	prefix := []evidenceToken{{kind: 'i', text: "prefix"}}
	source := `<outer><inner>{require("bun:test")}</inner></wrong>`
	for attempt := range 2 {
		tokens, consumed, ok := scanJSXEvidence(source, mode, prefix)
		if ok || consumed != 0 || len(tokens) != 1 || tokens[0] != prefix[0] {
			t.Fatalf("attempt %d: failed JSX retained tentative expressions: %v, %d, %v", attempt, tokens, consumed, ok)
		}
	}
}

func BenchmarkBunNestedJSXEvidence(b *testing.B) {
	for _, nesting := range []string{"children", "containers"} {
		for _, depth := range []int{8, 32, 64} {
			b.Run(nesting+"/"+strconv.Itoa(depth), func(b *testing.B) {
				source := `const view=` + strings.Repeat("<a>", depth) +
					`{` + strings.Repeat("0,", depth) + `require("bun:test")}` + strings.Repeat("</a>", depth) + `;`
				if nesting == "containers" {
					source = `const view=` + strings.Repeat("<a>{", depth) +
						`require("bun:test")` + strings.Repeat("}</a>", depth) + `;`
				}
				b.ReportAllocs()
				b.SetBytes(int64(len(source)))
				b.ResetTimer()
				for range b.N {
					if !importsBunTests(source, "case.test.tsx") {
						b.Fatal("descendant native require was not detected")
					}
				}
			})
		}
	}
}

func TestDetectBunFunctionTypeAssertionScopes(t *testing.T) {
	// Detection must erase the entire asserted type, but resume the real
	// expression in its enclosing async/generator scope, not a type's arrow.
	cases := []struct {
		name   string
		source string
		ext    string
		want   bool
	}{
		{"as function return before division", `const ratio = 8 as () => void / 2; require("bun:test").test("native",()=>{});`, ".tsx", true},
		{"satisfies function return before division", `const ratio = 8 satisfies () => void / 2; require("bun:test").test("native",()=>{});`, ".tsx", true},
		{"as nested function return before division", `const ratio = 8 as () => () => void / 2; require("bun:test");`, ".ts", true},
		{"satisfies nested function return before division", `const ratio = 8 satisfies () => () => void / 2; require("bun:test");`, ".tsx", true},
		{"as grouped function return before division", `const ratio = 8 as (() => (() => void)) / 2; require("bun:test");`, ".tsx", true},
		{"satisfies generic function return before division", `const ratio = 8 satisfies <T>() => () => void / 2; require("bun:test");`, ".tsx", true},
		{"as nested parameter function type before division", `const ratio = 8 as (callback: () => void) => void / 2; require("bun:test");`, ".ts", true},
		{"as function return before regexp operand", `const result = 8 as () => void && /require("bun:test")/.test("");`, ".tsx", false},
		{"satisfies function return before regexp operand", `const result = 8 satisfies () => void && /require("bun:test")/.test("");`, ".tsx", false},
		{"as function return before actual operand", `const result = 8 as () => void && require("bun:test");`, ".tsx", true},
		{"satisfies function return before actual operand", `const result = 8 satisfies () => void && require("bun:test");`, ".tsx", true},
		{"as type arrow preserves top level await", `const result = 8 as () => number; await /require("bun:test")/.test("");`, ".ts", false},
		{"satisfies type arrow preserves async scope", `async function f(){const result = 8 satisfies () => number; await /require("bun:test")/.test("");}`, ".tsx", false},
		{"as type arrow preserves generator scope", `function* f(){const result = 8 as () => number; yield /require("bun:test")/.test("");}`, ".ts", false},
		{"as function type before JSX text", `const value = 8 as () => void; const view = <Code>require("bun:test")</Code>;`, ".tsx", false},
		{"as function type before JSX expression", `const value = 8 as () => void; const view = <Code>{require("bun:test")}</Code>;`, ".tsx", true},
		{"satisfies function type before JSX text", `const value = 8 satisfies () => void; const view = <Code>require("bun:test")</Code>;`, ".tsx", false},
		{"satisfies function type before JSX expression", `const value = 8 satisfies () => void; const view = <Code>{require("bun:test")}</Code>;`, ".tsx", true},
		{"prefix function type resumes await regexp", `const result = <() => number> await /require("bun:test")/.test("");`, ".ts", false},
		{"prefix function type resumes await load", `const result = <() => number> await require("bun:test");`, ".ts", true},
		{"prefix nested function type resumes await regexp", `const result = <() => () => number> await /require("bun:test")/.test("");`, ".mts", false},
		{"prefix nested function type resumes await load", `const result = <() => () => number> await require("bun:test");`, ".mts", true},
		{"prefix grouped function type resumes await regexp", `const result = <(() => (() => number))> await /require("bun:test")/.test("");`, ".ts", false},
		{"prefix function parameter type resumes await regexp", `const result = <(callback: () => number) => void> await /require("bun:test")/.test("");`, ".ts", false},
		{"prefix generic function type resumes await regexp", `const result = <<T>() => () => T> await /require("bun:test")/.test("");`, ".ts", false},
		{"prefix generic function type resumes await load", `const result = <<T>() => () => T> await require("bun:test");`, ".ts", true},
		{"prefix type resumes direct regexp", `const result = <() => number> /require("bun:test")/.test("");`, ".ts", false},
		{"prefix type resumes generator yield regexp", `function* f(){yield <() => number> /require("bun:test")/.test("");}`, ".ts", false},
		{"prefix type preserves ordinary await identifier", `function f(){const await = 8; return <() => number> await / require("bun:test");}`, ".ts", true},
		{"generic runtime arrow keeps ordinary scope", `const result = <T>() => {const await = 8; return await / require("bun:test");};`, ".ts", true},
		{"generic runtime arrow keeps regexp opaque", `const result = <T>() => /require("bun:test")/.test("");`, ".ts", false},
		{"generic runtime arrow keeps async scope", `const result = async <T>() => await /require("bun:test")/.test("");`, ".ts", false},
		{"generic TSX runtime arrow keeps regexp opaque", `const result = <T,>() => /require("bun:test")/.test("");`, ".tsx", false},
		{"generic TSX runtime arrow retains module load", `const result = <T,>() => require("bun:test");`, ".tsx", true},
		{"TSX angle remains JSX text", `const result = <Code>require("bun:test")</Code>;`, ".tsx", false},
		{"TSX angle retains JSX expression", `const result = <Code>{require("bun:test")}</Code>;`, ".tsx", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json":       `{}`,
				"case.test" + tc.ext: tc.source,
			})
			if _, got := New().Detect(root); got != tc.want {
				t.Fatalf("Detect = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestDetectBunExportDefaultExpressionGoals(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   bool
	}{
		{"object division executes native test", `export default {} / require("bun:test").test("works", () => {}) / 2;`, true},
		{"commented object division", `export /* declaration */ default /* operand */ {} / require("bun:test") / 2;`, true},
		{"nested object division", `export default {value: {nested: 1}} / require("bun:test") / 2;`, true},
		{"grouped function division", `export default (function(){}) / require("bun:test") / 2;`, true},
		{"grouped class division", `export default (class {}) / require("bun:test") / 2;`, true},
		{"object division literal stays opaque", `export default {} / "require('bun:test')" / 2;`, false},
		{"default regexp stays opaque", `export default /require("bun:test")/.test("");`, false},
		{"object expression ends at semicolon", `export default {}; /require("bun:test")/.test("");`, false},
		{"function declaration permits regexp", `export default function(){} /require("bun:test")/.test("");`, false},
		{"generator declaration permits regexp", `export default function*(){} /require("bun:test")/.test("");`, false},
		{"async declaration permits regexp", `export default async /* function */ function(){} /require("bun:test")/.test("");`, false},
		{"newline function declaration permits regexp", "export default\nfunction(){} /require('bun:test')/.test('');", false},
		{"class declaration permits regexp", `export default class {} /require("bun:test")/.test("");`, false},
		{"abstract class declaration permits regexp", `export default abstract class {} /require("bun:test")/.test("");`, false},
		{"declaration preserves following import", `export default function(){} /ordinary/.test(""); require("bun:test");`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json": `{}`,
				"case.test.ts": tc.source,
			})
			if _, got := New().Detect(root); got != tc.want {
				t.Fatalf("Detect = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestDetectBunDeepLexicalScopes(t *testing.T) {
	const depth = 2048
	open, close := strings.Repeat("(", depth), strings.Repeat(")", depth)
	group := func(expression string) string { return open + expression + close }
	blocks, ends := strings.Repeat("{", depth), strings.Repeat("}", depth)
	cases := []struct {
		name   string
		source string
		ext    string
		want   bool
	}{
		{"async grouped regexp", `async function f(){return ` + group(strings.Repeat("await 0,", depth)+`await /require("bun:test")/.test("")`) + `;}`, ".cjs", false},
		{"async grouped native call", `async function f(){return ` + group(strings.Repeat("await 0,", depth)+`await require("bun:test")`) + `;}`, ".cjs", true},
		{"async nested blocks regexp", `async function f(){` + blocks + strings.Repeat("await 0;", depth) + `await /require("bun:test")/.test("");` + ends + `}`, ".cjs", false},
		{"async nested blocks native call", `async function f(){` + blocks + strings.Repeat("await 0;", depth) + `await require("bun:test");` + ends + `}`, ".cjs", true},
		{"ordinary parameter overrides outer async", `async function outer(){function f(await=8,value=` + group(`await / require("bun:test")`) + `){}}`, ".cjs", true},
		{"parameter nested async overrides ordinary scope", `function f(value=` + group(`async function(){return `+group(`await /require("bun:test")/.test("")`)+`;}`) + `){}`, ".cjs", false},
		{"generator grouped regexp", `function* f(){return ` + group(strings.Repeat("yield 0,", depth)+`yield /require("bun:test")/`) + `;}`, ".cjs", false},
		{"ordinary nested function overrides generator", `function* f(){` + blocks + `function inner(){const yield=8;return ` + group(`yield / require("bun:test")`) + `;}` + ends + `}`, ".cjs", true},
		{"async concise arrow overrides ordinary scope", `function f(){const g=async()=>` + group(`await /require("bun:test")/.test("")`) + `;}`, ".cjs", false},
		{"ordinary concise arrow overrides async scope", `async function f(){const g=()=>` + group(`await /require("bun:test")/2`) + `;}`, ".cjs", true},
		{"template inherits grouped async scope", `async function f(){return ` + group("`${await /require('bun:test')/.test('')}`") + `;}`, ".cjs", false},
		{"template nested function overrides generator", "function* f(){return " + group("`${(()=>{const yield=8;return "+group(`yield / require("bun:test")`)+";})()}`") + ";}", ".cjs", true},
		{"JSX inherits grouped generator scope", `function* f(){return ` + group(`<Code>{yield /require("bun:test")/}</Code>`) + `;}`, ".tsx", false},
		{"JSX nested function overrides async scope", `async function f(){return ` + group(`<Code>{()=>{const await=8;return `+group(`await / require("bun:test")`)+`;}}</Code>`) + `;}`, ".tsx", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBunFiles(t, root, map[string]string{
				"package.json":       `{}`,
				"case.test" + tc.ext: tc.source,
			})
			if _, got := New().Detect(root); got != tc.want {
				t.Fatalf("Detect = %v; want %v", got, tc.want)
			}
		})
	}
}

func BenchmarkBunDeepLexicalScopeEvidence(b *testing.B) {
	for _, nesting := range []string{"parens", "braces"} {
		for _, count := range []int{1000, 10000} {
			b.Run(nesting+"/"+strconv.Itoa(count), func(b *testing.B) {
				source := `async function f(){` + strings.Repeat("(", count) +
					strings.Repeat("await 0,", count) + `await require("bun:test")` +
					strings.Repeat(")", count) + `;}`
				if nesting == "braces" {
					source = `async function f(){` + strings.Repeat("{", count) +
						strings.Repeat("await 0;", count) + `await require("bun:test");` +
						strings.Repeat("}", count) + `}`
				}
				b.ReportAllocs()
				b.SetBytes(int64(len(source)))
				b.ResetTimer()
				for range b.N {
					if !importsBunTests(source, "case.test.cjs") {
						b.Fatal("native require was not detected")
					}
				}
			})
		}
	}
}

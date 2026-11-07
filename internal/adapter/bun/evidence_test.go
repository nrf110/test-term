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

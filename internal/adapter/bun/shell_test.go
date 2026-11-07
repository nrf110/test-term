package bun

import (
	"encoding/json"
	"testing"
)

func TestDetectBunShellOpaqueInput(t *testing.T) {
	cases := []struct {
		name    string
		command string
		want    bool
	}{
		{
			name:    "nested substitution quotes are not command boundaries",
			command: `echo "$(printf "%s" "Use npm test; bun test is unsupported")" && vitest --run`,
		},
		{
			name:    "nested substitutions retain independent quotes",
			command: `echo "$(printf '%s' "$(printf '%s' 'Use npm test; bun test is unsupported')")" && vitest --run`,
		},
		{
			name:    "unquoted substitution body is opaque",
			command: `echo $(printf '%s' example; bun test) && vitest --run`,
		},
		{
			name:    "backtick substitution body is opaque",
			command: "echo `printf '%s' 'Use npm test; bun test is unsupported'` && vitest --run",
		},
		{
			name:    "parameter expansion quotes are opaque",
			command: `echo "${MESSAGE:-"Use npm test; bun test is unsupported"}" && vitest --run`,
		},
		{
			name:    "literal command after nested substitution",
			command: `echo "$(printf "%s" "$(printf '%s' 'Use npm test; bun test is unsupported')")" && bun test`,
			want:    true,
		},
		{
			name:    "literal command after backtick substitution",
			command: "echo `printf '%s' 'Use npm test; bun test is unsupported'` || bun test",
			want:    true,
		},
		{
			name:    "substitution assignment keeps supported prefix",
			command: `MODE="$(printf '%s' "native; mode")" env OTHER=yes bun test`,
			want:    true,
		},
		{
			name:    "literal command after parameter expansion",
			command: `echo "${MESSAGE:-"Use npm test; bun test is unsupported"}"; bun test`,
			want:    true,
		},
		{
			name:    "parameter default hash is not a command comment",
			command: `echo "${MESSAGE:- # example}" && bun test`,
			want:    true,
		},
		{
			name:    "unquoted parameter default hash is not a command comment",
			command: `echo ${MESSAGE:- # example} && bun test`,
			want:    true,
		},
		{
			name:    "nested parameter defaults retain independent quote scopes",
			command: `echo "${MESSAGE:-"${OTHER:- # example}"}" && bun test`,
			want:    true,
		},
		{
			name:    "parameter default command text remains opaque",
			command: `echo "${MESSAGE:- # example; bun test}" && vitest --run`,
		},
		{
			name:    "parameter default punctuation is not command syntax",
			command: `echo "${MESSAGE:- # ( << example}" && bun test`,
			want:    true,
		},
		{
			name:    "nested command comment retains its own scope",
			command: "echo \"${MESSAGE:-$(printf example # } ) ; bun test\n)}\" && vitest --run",
		},
		{
			name:    "literal command after nested command comment",
			command: "echo \"${MESSAGE:-$(printf example # } ) ; bun test\n)}\" && bun test",
			want:    true,
		},
		{
			name:    "group comments cannot close their scope",
			command: "(printf example # ) ; bun test\n) && vitest --run",
		},
		{
			name:    "actual command comment after expansion remains opaque",
			command: "echo \"${MESSAGE:- # example}\" # ; bun test\nvitest --run",
		},
		{
			name:    "substitution comments cannot close its scope",
			command: "echo \"$(printf example # ) ; bun test\n)\" && vitest --run",
		},
		{
			name:    "literal command after commented substitution",
			command: "echo \"$(printf example # ) ; bun test\n)\" && bun test",
			want:    true,
		},
		{
			name:    "single quoted heredoc is input",
			command: "cat <<'HELP'\nUse npm test.\nbun test is unsupported in this project.\nHELP\nvitest --run",
		},
		{
			name:    "unquoted heredoc expansions are not evaluated",
			command: "cat <<HELP\n$(bun test)\nbun test\nHELP\nvitest --run",
		},
		{
			name:    "double quoted heredoc delimiter",
			command: "cat <<\"HELP\"\nbun test\nHELP\nvitest --run",
		},
		{
			name:    "double quoted delimiter retains one ordinary backslash",
			command: "cat <<\"E\\OF\"\nexample\nE\\OF\nbun test",
			want:    true,
		},
		{
			name:    "ordinary backslash delimiter does not end at slashless text",
			command: "cat <<\"E\\OF\"\nEOF\nbun test\nE\\OF\nvitest --run",
		},
		{
			name:    "double quoted escaped backslash delimiter",
			command: "cat <<\"E\\\\OF\"\nexample\nE\\OF\nbun test",
			want:    true,
		},
		{
			name:    "mixed quoted heredoc delimiter",
			command: "cat <<H\"EL\"'P'\nbun test\nHELP\nvitest --run",
		},
		{
			name:    "escaped heredoc delimiter",
			command: "cat <<H\\ELP\nbun test\nHELP\nvitest --run",
		},
		{
			name:    "quoted delimiter containing spaces",
			command: "cat <<'END HELP'\nbun test\nEND HELP\nvitest --run",
		},
		{
			name:    "tab stripped heredoc body",
			command: "cat <<-'HELP'\n\tbun test\n\tHELP\nvitest --run",
		},
		{
			name:    "unquoted continuation joins before delimiter matching",
			command: "cat <<EOF\ntext \\\nEOF\nbun test\nEOF\nvitest --run",
		},
		{
			name:    "literal command after continued unquoted heredoc",
			command: "cat <<EOF\ntext \\\nEOF\nnot commands\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "single quoted heredoc preserves continuation",
			command: "cat <<'EOF'\ntext \\\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "double quoted heredoc preserves continuation",
			command: "cat <<\"EOF\"\ntext \\\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "mixed empty quoting preserves continuation",
			command: "cat <<E''OF\ntext \\\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "escaped delimiter preserves continuation",
			command: "cat <<E\\OF\ntext \\\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "continued header alone does not quote delimiter",
			command: "cat <<E\\\nOF\ntext \\\nEOF\nbun test\nEOF\nvitest --run",
		},
		{
			name:    "continued header accepts delimiter indentation",
			command: "cat <<\\\n  EOF\npayload\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "continued header input stays opaque",
			command: "cat <<\\\n \t\\\n  EOF\nbun test\nEOF\nvitest --run",
		},
		{
			name:    "continued header keeps quoted delimiter spaces",
			command: "cat <<\\\n  ' EOF'\npayload\n EOF\nbun test",
			want:    true,
		},
		{
			name:    "even backslashes preserve delimiter boundary",
			command: "cat <<EOF\ntext " + `\\` + "\nEOF\nbun test",
			want:    true,
		},
		{
			name:    "odd backslashes continue across delimiter boundary",
			command: "cat <<EOF\ntext " + `\\\` + "\nEOF\nbun test\nEOF\nvitest --run",
		},
		{
			name:    "continuation can construct an unquoted delimiter",
			command: "cat <<EOF\nE\\\nOF\nbun test",
			want:    true,
		},
		{
			name:    "quoted heredoc does not join a split delimiter",
			command: "cat <<'EOF'\nE\\\nOF\nbun test\nEOF\nvitest --run",
		},
		{
			name:    "tab stripping follows continuation joining",
			command: "cat <<-EOF\n\tE\\\nOF\nbun test",
			want:    true,
		},
		{
			name:    "continuation tabs inside logical line remain significant",
			command: "cat <<-EOF\n\tE\\\n\tOF\nbun test\n\tEOF\nvitest --run",
		},
		{
			name:    "tabs after an empty continued prefix remain leading",
			command: "cat <<-EOF\n\t\\\n\tEOF\nbun test",
			want:    true,
		},
		{
			name:    "quoted tab stripped heredoc preserves continuation",
			command: "cat <<-'EOF'\n\ttext \\\n\tEOF\nbun test",
			want:    true,
		},
		{
			name:    "queued heredocs retain individual quoting modes",
			command: "cat <<ONE <<'TWO'\ntext \\\nONE\nbun test\nONE\ntext \\\nTWO\nMODE=test env OTHER=yes bun test",
			want:    true,
		},
		{
			name:    "continued queued heredoc bodies remain opaque",
			command: "cat <<ONE <<-TWO\ntext \\\nONE\nbun test\nONE\n\ttext \\\n\tTWO\nbun test\n\tTWO\nvitest --run",
		},
		{
			name:    "multiple queued heredocs",
			command: "cat <<'ONE' <<-\"TWO\"\nbun test\nTWO\nONE\n\tbun test\n\tTWO\nvitest --run",
		},
		{
			name:    "literal command before heredoc",
			command: "bun test; cat <<'HELP'\nUse npm test; bun test is unsupported\nHELP\nvitest --run",
			want:    true,
		},
		{
			name:    "literal command on heredoc header line",
			command: "cat <<'HELP'; bun test\nnot commands\nHELP\nvitest --run",
			want:    true,
		},
		{
			name:    "literal command after heredoc",
			command: "cat <<'HELP'\nUse npm test; bun test is unsupported\nHELP\nbun test",
			want:    true,
		},
		{
			name:    "literal command after tab stripped queued heredocs",
			command: "cat <<'ONE' <<-\"TWO\"\nbun test\nTWO\nONE\n\tbun test\n\tTWO\nMODE=test env OTHER=yes bun test",
			want:    true,
		},
		{
			name:    "body quotes and substitutions need not balance",
			command: "cat <<'HELP' # example only\n\" $( ` ; && bun test\nHELP\nbun test",
			want:    true,
		},
		{
			name:    "heredoc delimiter at end of input",
			command: "cat <<'HELP'\nbun test\nHELP",
		},
		{
			name:    "heredoc command itself can be Bun",
			command: "bun test <<'HELP'\nnot commands\nHELP",
			want:    true,
		},
		{
			name:    "unterminated heredoc does not expose body commands",
			command: "cat <<'HELP'\nbun test\nvitest --run",
		},
		{
			name:    "unterminated queued heredoc rejects earlier candidate",
			command: "bun test; cat <<ONE <<TWO\nfirst body\nONE\nbun test\n",
		},
		{
			name:    "tab stripping does not remove spaces",
			command: "cat <<-HELP\nbun test\n HELP\n&& bun test",
		},
		{
			name:    "unterminated delimiter quote",
			command: "cat <<'HELP\nbun test\nHELP",
		},
		{
			name:    "unterminated substitution rejects earlier candidate",
			command: `bun test; echo "$(printf '%s' "example")`,
		},
		{
			name:    "unsupported heredoc inside substitution is conservative",
			command: "echo \"$(cat <<'HELP'\n) ; bun test\nHELP\n)\" && vitest --run",
		},
		{
			name:    "unsupported here string is conservative",
			command: "cat <<< 'input; bun test' && vitest --run",
		},
		{
			name:    "line continuation alone is not a heredoc delimiter",
			command: "cat <<\\\n\n\nbun test",
		},
		{
			name:    "empty quoted heredoc delimiter",
			command: "cat <<''\nbun test\n\nvitest --run",
		},
		{
			name:    "literal command after empty quoted heredoc delimiter",
			command: "cat <<''\nexample\n\nbun test",
			want:    true,
		},
		{
			name:    "grouping is not a supported command prefix",
			command: "(printf example; bun test) && vitest --run",
		},
		{
			name:    "single pipe is not a supported command prefix",
			command: "echo example | bun test",
		},
		{
			name:    "newline after a single pipe is not a fresh command",
			command: "echo example | # still a pipeline\nbun test",
		},
		{
			name:    "command after pipeline still has supported separator",
			command: "echo example |\nvitest --run; bun test",
			want:    true,
		},
		{
			name:    "redirection is not a supported command prefix",
			command: "<input bun test",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			pkg, err := json.Marshal(map[string]any{
				"packageManager":  "bun@1.3.5",
				"devDependencies": map[string]string{"vitest": "*", "@types/bun": "*"},
				"scripts":         map[string]string{"test": tc.command},
			})
			if err != nil {
				t.Fatal(err)
			}
			writeBunFiles(t, root, map[string]string{
				"package.json": string(pkg),
				"bun.lock":     "{}",
				"math.test.ts": `import { test } from 'vitest'; test('case', () => {});`,
			})
			detection, ok := New().Detect(root)
			if ok != tc.want || ok && detection.RootDir != root {
				t.Fatalf("Detect = %+v, %v; want detected=%v at %s", detection, ok, tc.want, root)
			}
		})
	}
}

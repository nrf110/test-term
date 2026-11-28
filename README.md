# tt

A terminal-UI test runner for polyglot projects.

`tt` auto-discovers tests across multiple language ecosystems, shows them in a
hierarchical tree with live status, and runs them locally or on a remote
machine. A single engine serves multiple observers — a local TUI, a remote TUI,
and AI agents over MCP all watch and drive the **same** test session.

<p align="center">
  <img src="screenshot.png" alt="tt running its own Go test suite: a tree of tests grouped by package, all passing, with a summary header and keybinding footer" width="480">
</p>

## Features

- **Multiple frameworks** in one view: Go (`go test`), **Vitest**, **pytest**, and
  **Bun native tests** (`bun test`).
- **Tree view** suited to hierarchical BDD/spec suites (describe/it, classes,
  parametrized cases), with live pass/fail/skip status and roll-ups.
- **Headless engine**: run tests on a remote/sandboxed devbox and observe them
  locally — local and remote are the same code path.
- **MCP server**: an AI agent can trigger runs and read failures over MCP while
  your TUI watches the same live session.
- **Jump to failure**: open the failing test in your editor (configurable;
  works with Warp's clickable `file:line:col` too).

## Install

Homebrew (macOS and Linux):

```sh
brew install nrf110/tap/tt
```

With the Go toolchain:

```sh
go install github.com/nrf110/test-term/cmd/tt@latest
```

Or download a prebuilt binary from the [releases page](https://github.com/nrf110/test-term/releases).

## Usage

```sh
tt                 # discover + run tests in the current directory (TUI)
tt ./path/to/proj  # ...in a specific directory
tt serve           # headless engine for remote/agent access (loopback by default)
tt connect <addr>  # attach the TUI to a remote engine
```

Running `tt` discovers tests, opens the TUI, and auto-runs everything. The TUI
attaches to an in-process engine over a loopback socket — the exact same client
path used for remote engines.

### Keybindings

| Key | Action |
|-----|--------|
| `↑`/`k`, `↓`/`j` | move the cursor |
| `space` | expand / collapse a container |
| `→`/`l`, `←`/`h` | expand / collapse |
| `enter` | run the selected node |
| `a` | run all |
| `r` | rerun failed |
| `c` | cancel the running run |
| `o` | open the selected test in your editor |
| `/` | filter the tree |
| `?` | help |
| `q` | quit |

## Supported frameworks

| Ecosystem | Detection | Notes |
|-----------|-----------|-------|
| **Go** | `go.mod` | Uses `go test -json`; discovery via `go list` + AST. |
| **Vitest** | vitest config or `vitest` in `package.json` | Uses the JSON reporter; files discovered by glob, test cases populate on run. |
| **pytest** | `pytest.ini`/`conftest.py`/test files | Discovery via `--collect-only`; runs via the **`pytest-reportlog`** plugin. |
| **Bun** | `bun test` script, `[test]` in `bunfig.toml`, or `bun:test` imports in test files | Live native inspector events; native JUnit reconciles results lost at process exit. Requires Bun 1.3.5+. Selected/rerun-failed tests run their containing files. |

### pytest requires `pytest-reportlog`

The pytest adapter streams results via the
[`pytest-reportlog`](https://pypi.org/project/pytest-reportlog/) plugin, which
keeps node IDs consistent between discovery and execution:

```sh
pip install pytest-reportlog
```

If it's missing, `tt` shows a setup-error node explaining how to install it.

### Bun native tests

Install [Bun](https://bun.com/docs/installation) 1.3.5 or newer on PATH, then run
`tt` in a project using `bun:test`. No reporter package or npm install is needed.
Using Bun only as a package manager or to launch Vitest does not enable this adapter.
Quoted command examples (including ANSI-C strings), nested command substitutions,
heredoc input (including numeric file descriptors, ANSI-C quoting, literal
substitution/arithmetic-shaped delimiters, continued logical lines, and indented
continued headers), BOM-prefixed hashbangs, commented-out imports,
and JSX text remain opaque to detection, including JSX tag comments, generic
components, and generic-arrow initializers with typed returns. Their JSX expression
containers still provide executable module evidence. Backslash-newline continuations
preserve expansion openers and logical
comment boundaries, and can join `&&` and `||` command prefixes. Continued `<<`
operators inside opaque command scopes conservatively provide no script evidence.
Arithmetic expansions, including zsh `$[...]`, keep subscripts opaque and distinguish
shifts from heredocs. Function bodies stay opaque, including keyword-only definitions
after pipelines/background commands, multi-character leading redirections, zsh short
conditionals (including negated bracket conditions and later `else` branches),
multi-iterator short `for`/`foreach` headers, arithmetic short loops, named `coproc`
commands, `repeat` prefixes, `always` cleanup blocks, parenthesized `case` arms,
multiple zsh names, and negation, `time`, grouping, or zsh modifiers.
This includes delimiter-free `for`/`select name do` headers, Bash `time --` and
`time -p --` prefixes, and named coprocesses with non-brace compound commands.
Case-arm patterns, including literal `function` names and nested cases, remain data
rather than function declarations; real function bodies inside arms stay opaque.
`command -v`/`-V` operands remain ordinary query arguments. Conditional `[[ ... ]]`
operands remain opaque across their internal `&&` and `||` operators, including
inside functions and command substitutions.
Process substitutions inside conditionals retain their own command scope, including
heredocs. Combined Bash output redirections (`&>` and `&>>`) remain redirections,
not command separators.
Empty array assignments, completed function pipelines, and zsh `&|` disown operators
preserve following command prefixes. Array-assignment subscripts remain opaque,
including associative keys containing spaces or semicolons. Ordinary bracket globs
remain command arguments rather than assignment syntax. Nested parameter-default
braces and quoted substring-arithmetic and parameter-length subscripts remain opaque; unsupported compound function bodies
and command substitutions, including zsh clobber-redirection-prefixed compounds and
`repeat`/`foreach` scopes, provide no script evidence.
Shell-dependent nested quoting in heredoc delimiters is rejected conservatively
rather than exposing ambiguous input as executable commands.
Carriage returns remain literal shell-word bytes, not separators. Backtick-shaped
heredoc delimiters remain literal. ANSI-C delimiter escapes are decoded only when
Bash 3.2 and zsh agree; locale-translated delimiters, ambiguous SOH/DEL bytes, and
shell-dependent escape forms conservatively provide no script evidence.
Quoted SOH/DEL delimiters remain unsupported regardless of quote style.
Tab-stripped heredocs retain unambiguous continuation boundaries; shell-dependent
continued terminators provide no script evidence.
Double-quoted parameter defaults retain their enclosing quote context, including
zsh's literal apostrophes; Bash removal, replacement, and case-conversion patterns
honor their own quoting. ANSI-C quoted operands inside double-quoted parameter
expansions are shell-dependent and conservatively provide no script evidence.
Nested command substitutions have independent quoting. Process-substitution
suffixes remain part of the same word, so literal hashes do not become comments.
ANSI-shaped text inside backtick substitutions cannot hide their closing backtick.
Executable JSX expressions, constrained, defaulted, and `const` TSX generic arrows
(including opening comments), TypeScript angle,
non-null and compound type assertions, asserted direct `require` callees, and
parenthesized, optional and generic calls (including escaped identifiers,
`as`/`satisfies`, nested type-parameter defaults and mapped
template key types), BOM-prefixed imports, escaped module specifiers, quoted namespace exports,
and generic dynamic import options are recognized using the source file's lexical
mode. Bun-accepted legacy escapes are recognized in strict and module sources as
well as CommonJS; native closing HTML line comments remain opaque.
Literal module arguments may also use balanced parentheses and erased assertions,
including complete template-literal types with negative numeric interpolations.
Negative array element types after `readonly`, negative literal types after `keyof`
and predicate `is`, contextual `await`/`yield`
predicate parameters, modifier-prefixed newline members after completed return types,
setters, unnamed call signatures, readonly indexes, and unannotated or generic/optional
methods, including computed method/accessor names, are recognized. Erased type queries
with private or keyword-named members, and ordinary namespace-qualified keyword
types, preserve callee and module-argument assertions.
A type query followed by a standalone parenthesized expression is not a runtime
module call.
JSX qualified names, self-closing tags,
and closing tags accept native trivia without exposing literal child text as code.
Erased generic function types in parameter annotations (including constructor
parameter properties), ordinary arrow return annotations, interfaces, and generic-call
arguments are not JSX. Generic-arrow heads use JavaScript identifiers, so hyphenated
JSX tag names remain JSX.
Nested JSX children and executable expression containers
share one token accumulator rather than copying descendant tokens at every enclosing
tag or container; failed recognition shares suffix results per lexical goal.
JSX and template expression containers preserve argument boundaries. Lexical scope
lookups retain the active function context without scanning enclosing grouping
parentheses. Type-argument and erased-assertion lookahead is shared across call
matching instead of repeatedly scanning comparison suffixes. Runtime calls (including computed and grouped callees),
tagged templates, class expressions, object spreads, yield expressions,
bare-parameter synchronous/async arrows, runtime `import.meta` and `super`/private-member
expressions on arbitrary receivers, method implementations, conditionals, runtime-only operators, and
regexp literals cannot masquerade as type arguments, including comparisons nested inside real delimiters;
instantiation expressions preserve `instanceof`, XOR, template-tag, `<=`, and `<<`
continuations. Direct `require` calls may include Bun's ignored extra arguments;
dynamic imports retain their own argument boundaries. Conditional assertions and
defaulted generic function assertions preserve executable module calls.
Infix `as`/`satisfies` assertions do not turn runtime comparisons into type arguments.
Prefix and infix function-type assertions keep erased parameter/return syntax out
of runtime arrow scopes, preserving division and the actual operand's `await`
regexp context.
ASI after a completed assertion restores `await`/`yield` regexp context without
terminating unfinished multiline types.
Defaulted generic async arrows retain their async scope; switch-case colons restore
the enclosing scope after concise-arrow case expressions.
Generic call arguments inside concise async arrows preserve the arrow's async scope.
Member-decorator expressions and decorated computed-method bodies remain executable
evidence, while decorated generator bodies retain generator context. Decorator names
do not become async method modifiers.
Regular expressions remain distinct from division after default-exported object
expressions and interface declarations, ASI declarations,
TypeScript aliases (including after expression ASI), uninitialized JS/TS bindings,
variable annotations, generic interface/class declarations,
decorated or modified class declarations, typed function/method bodies (including
string/numeric/private names, function-typed fields, and computed-method ASI
boundaries), ambient signatures with or without return annotations, `declare global`,
restricted statements (including escaped jump labels and generator `yield`), `with`
and `debugger` after ASI, prefix
updates, superclass arrays, `for await` loops, `using` loop bindings, class static
blocks, conditionals,
catch blocks, and member calls, including private members. Parameter defaults,
template interpolations, private/computed async methods, and generic/typed arrows
preserve function context; neighboring methods reset their async state independently.
Erased function-type arrows in generic constraints and return annotations do not
introduce runtime scope; constraint methods retain their enclosing function header.
Type-member classification applies only to erased type contexts, so runtime module
calls inside function bodies remain executable evidence.
Class-field initializers remain executable after nested function bodies.
Typed `using`/`await using` declarations and completed destructuring patterns,
including empty bindings, retain their erased annotation context.
Concise arrows, completed annotations, and standalone blocks honor ASI, including
literal- and punctuation-led statements and runtime IIFEs after completed annotations
or ambient signatures;
conditional colons restore enclosing arrow scopes. Contextual `of`, `yield`, and
`await`, decimal conditionals, optional TypeScript members, multi-binding annotations,
assertion types, and `extends` operands preserve regexp/division context. Standalone
`namespace` and `module` identifiers do not introduce declarations. Unicode line endings, JSX delimiter trivia,
whitespace, and trailing-comma calls are honored. Parameter defaults remain opaque,
while genuine command prefixes after them still count.
Contextual `let in`/`let instanceof` expressions are not mistaken for binding declarations.
Semicolonless static imports and re-exports restore following regexp statements; function-shaped
return annotations retain their pending async implementation context.

Discovery lists test files without executing them and honors the case-sensitive
`scripts` property in `package.json` and `[test].root` keys in `bunfig.toml`,
matching Bun's handling of unknown keys. Package manifests accept comments, Unicode
trivia, single-quoted strings, trailing commas, a leading UTF-8 BOM, and native
hexadecimal/vertical-tab string escapes. Native radix, fractional, and separated
numeric literals, including trivia after unary minus, normalize to JSON without
changing their values or script contents. As in native Bun, the leading manifest
value is used without requiring JSON EOF; numeric lookahead stops at the first
lexer token. Legacy-octal prefixes cannot continue into fractional or exponent
forms. The first top-level `scripts` property wins; duplicate
script names retain their last nonempty string value, matching native Bun. Empty
script names provide no evidence. Empty and non-string values do not erase earlier
commands or suppress valid native-test commands in other entries.
Commas in empty containers or after missing property values do not supply script
evidence.
Bun-compatible TOML table reopenings merge distinct fields in source order without
reparsing or retaining growing document prefixes. A leading BOM and native CR/U+2028/
U+2029 syntax line separators and semicolon-prefixed comment lines are accepted
without rewriting quoted values. Same-line assignments, even without intervening
whitespace, quoted-key colon assignments, native bare keys such as `$DEBUG`, and
native bare string values (including `@`-prefixed names and `inf`/`nan`),
identity escapes,
zero-padded braced Unicode escapes, and multiline continuations retain Bun's root
semantics, including Bun 1.3.5's swapped tab/form-feed escapes.
Multiline strings preserve their initial newline and standalone carriage returns.
Legacy-octal and uppercase-radix integers, signed numbers with horizontal whitespace
after their sign, and fractional values such as `.5` and `1.`, normalize without
changing their native values; wide integers follow native floating-point rounding,
and overflowing floats retain their native infinity values.
Duplicate values and scalar/table conflicts remain configuration errors.
Non-string `test.root` values use the project root, matching native Bun.
Non-table `test` settings are ignored and do not themselves enable Bun detection.
Relative `test.root` values resolve from the physical project directory, including
projects opened through symlinks;
missing or dangling configured roots produce discovery errors. A matching test
file can itself be the configured root. macOS case aliases resolve to the same
physical identities and source locations. Existing symlink prefixes resolve before
parent (`..`) components are collapsed, including project marker lookups, nearest
project boundaries, mapped sources that do not exist on disk, and configured roots.
Local file URLs accept case-insensitive schemes and `localhost` authorities,
including drive-qualified Windows paths. Raw Windows root-relative sources resolve
from their drive root rather than the project directory. Remote-authority URLs do
not become navigation targets.
Sources on a different Windows drive use escaped absolute file identities.
File IDs escape `%`
and `:` without changing displayed filenames, keeping raw paths distinct from
generated suite/test IDs. Symlink entrypoints retain their runnable filenames for
selected reruns, including explicitly configured files without test suffixes,
independently of their canonical source locations. Cached aliases are revalidated
before selection, so removed or retargeted links cannot redirect reruns.
Uppercase-extension sources and aliases use temporary lowercase-extension symlinks
for selected reruns when needed by Bun's CLI, including aliases to extensionless
sources. Known runnable sources are normalized without scanning unrelated project
paths for aliases. Their physical source and declaration IDs remain unchanged, and
the project is not modified.
Only regular test files and symlinks to regular files are runnable. FIFOs, sockets,
and other special files are ignored, including when configured as the file root.
Dangling test-file symlinks are ignored unless explicitly configured as the root.
Project markers must also be regular files or symlinks to them. Special
`package.json` files provide no script evidence, and discovery rejects special
`bunfig.toml` files without opening them.
Directory symlinks are followed once per physical directory, bounding cycles and
duplicate aliases. Unrelated cyclic file links do not prevent discovery. Unreadable
child directories and cyclic test candidates do not hide accessible siblings from
detection or partial discovery; their access errors and explicit-root failures still
surface. Runtime-only file aliases are recovered lazily for selected reruns, including
case-insensitive test-name suffixes with native-supported lowercase file extensions
and generated trees omitted by static discovery. Recovery searches the configured
test root before unrelated project paths.
Once every selected alias is recovered, unrelated traversal errors do not block the
rerun; cancellation and unresolved-entrypoint errors still surface.
Suites and cases populate live during execution, including nested describes,
skipped tests, and repeated `test.each` cases. Empty describes retain internal
metadata but appear only when a test descendant needs their hierarchy; empty files
remain discoverable. Bun's configuration and preloads remain in effect.
Configured `rerunEach` executions reuse declaration identities without merging
distinct same-line cases. Earlier repeated outcomes remain available for report
validation but cannot overwrite the latest execution's public result, including
when cancellation or transport failure cleans up an earlier active repeat.
Repeated declarations refresh test and suite source metadata without changing
their identities, including clearing navigation targets when source becomes unknown.
Final-report retry corrections likewise restore declaration navigation, or clear
it when unknown, rather than retaining an earlier failure's stack-frame location.
Declaration counters and dependency waitlists publish new cases without rescanning
the complete declaration history.

Results stream through Bun's inspector as tests run. Native setup/teardown hooks
wait for inspector acknowledgements, flushing declarations and results while Bun
is still running even for fast generated suites. These barriers resume on
acknowledgement, without sleeps or process-wide exit prevention. `tt` also reads
Bun's native JUnit report to repair missing terminal events on shutdown paths that
bypass teardown, when live declarations establish their identities.
Uniquely owned report reasons also enrich generic live failures, including
unexpectedly passing `.failing` tests and assertion-count mismatches, without replacing
actual inspector error details or live durations.
For completed duplicates, status and ancestry constrain report ownership; generic
failure detail is enriched only when every feasible assignment agrees on it.
An additional temporary native preload evaluates the observer after project preloads,
without rewriting project files or configuration. The inspector precompiles only
the adapter module before project preloads run, using its canonical preload path
as the module-cache key. Project file-loader transformations therefore never receive
the observer source, without disabling project plugins or changing teardown order.
Auto-continuing debugger probes target a nonce-named function rather than a source line.
Probes carry ordered control messages independently of project console mocks,
without printing or filtering user output. Observer code remains excluded from
project coverage.
Missing reports are accepted for zero-test runs only after both file-local and
global teardown complete and an inspector flush resumes; premature exits during
evaluation or hooks are errors.
Focused runs can omit unstarted declarations; these become skipped only after live
execution and ancestry establish which subset the report identifies. Coupled
reconciliation can exchange optional owners with omitted declarations; ambiguous
omissions remain reporting errors.
Recovered durations use only globally feasible ancestry assignments: a uniquely
identified report case retains its duration, while genuinely ambiguous duplicate
timings remain zero.
Equivalent sibling timing choices reuse globally coherent assignment witnesses.
Impossible concrete-lineage targets share negative proofs across siblings; a
leaf-specific outcome failure never disproves the whole lineage. Selected-leaf
search state is released after each query instead of retaining wide keys per test.
Completed duplicate outcomes stay unchanged. Missing declarations or ambiguous
duplicate outcomes produce a **Bun runtime** error instead of invented nodes or
guessed results.
Outcome-derived ancestry cannot make a previously ambiguous completed result
eligible for correction.
Duplicates under disjoint report ancestries reconcile independently. Groups sharing
optional live scopes or declaration capacities are solved together; independent
groups do not share whole-forest memo keys or repeat one another's flow queries.
Overlapping candidates use capacitated ancestry/outcome classes instead of per-case dense graphs.
Each shared anonymous suite keeps one include/omit decision across all its children,
including duplicate declarations sharing a name and line. Structural, cardinality,
and completed-outcome constraints propagate across declaration groups; genuinely
ambiguous identities or outcomes remain reporting errors.
Concrete prefix-count constraints preserve complete ordered report paths across
overlapping 64-scope windows, including segments around mandatory named scopes.
Feasibility checks do not enumerate the include/omit histories of anonymous scopes.
Anonymous describes and nesting beyond that native report ancestry window retain
their full live hierarchy during reconciliation.
Ancestry components remain distinct even when suite names contain NUL characters.
Multiline, control-character, and noncharacter titles retain their original names,
identities, and available source locations when matched against Bun's XML-encoded
names. The native XML compatibility handling is reversible; malformed Unicode
references and XML syntax remain reporting errors.
Invalid literal characters in XML comments and processing instructions are rejected.
Control-bearing entrypoint paths are matched against their native XML
representation without changing runnable file identities or source locations.
JUnit file attributes remain raw filesystem paths: literal `file:/` names and
percent-bearing filenames are not URL-decoded.
Bun's working-directory string-prefix stripping, including external sibling paths,
is reproduced only for report comparison; physical ownership and source locations
remain unchanged.
On Windows, report comparison accepts both slash and backslash path separators.
A passive JSC loader observer installed by the additional native preload identifies
the native entrypoint before evaluation. It covers cached helpers, direct `Bun.jest`
calls, and extensionless paths that bypass Bun's plugin dispatch.
Imported helpers, including
top-level declarations and test-named sources outside the test root, stream live
under their owning test file while retaining their original source locations.
Empty names and declarations without source metadata remain in the live tree.
Unknown declaration locations, non-file source URLs, and remote file-URL authorities
are not mapped to local files; local `localhost` authorities are case-insensitive.
Rediscovery clears stale local metadata when declarations change to unknown or
virtual sources, including across serialized events; later local metadata restores
source navigation.
Remote stack frames do not interrupt ordinary test reporting. Available user-code
failure frames still provide jump targets.
Project sources, configuration, and preloads are not rewritten.
The observer does not install or modify project plugins, so
`Bun.plugin.clearAll()` retains its native behavior.
Selecting a test/suite or rerunning failures executes its entire owning test file,
not the helper source file or an exact test-name filter. Successful zero-case runs
remain successful even when Bun writes no report, including empty focused scopes;
unexecuted declarations become skipped.

Missing Bun, incompatible inspector capabilities, and execution/reporting errors
appear as a **Bun runtime** error node, independently of real runnable filenames.
Bun's inspector parser can reject source accepted by plain `bun test`, including
local `await` bindings inside a module and newline-bearing source paths. These remain
visible native errors; `tt` does not rewrite project code to bypass them.
Concurrent errors without an inspector test ID are labeled as shared context rather
than attributed to an arbitrary test. Source previews are shown in source order.
Ambiguous frame locations stay in labeled context text, not editor jump targets.
Only uniquely attributed user frames override declaration source locations.
Each retry restores its declaration location before applying new uniquely
attributed frames; frameless and concurrent errors cannot retain the preceding
attempt's assertion jump target.
Setup and other out-of-test errors retain their usable user frames and first
source jump target, including when later infrastructure diagnostics are appended.
A later source-less infrastructure diagnostic clears the previous run's source
location, including TUI details and editor navigation.
Empty exception names/messages are accepted as native error details; active tests
retain ordinary or expected-failure outcomes instead of becoming protocol errors.
Unexpected inspector transport failures, including oversized messages, remain
visible even when Bun exits immediately afterward.

Native process exit is tracked independently of output-pipe draining. A successful
Bun exit remains successful when an unreferenced subprocess retains an inherited
stream. Cancellation still stops Bun and bounds pipe cleanup; tests remain
responsible for cleaning up their own background subprocesses.

## Configuration

`tt` reads an optional TOML config from (later overrides earlier):

1. `~/.config/tt/config.toml` (or `$XDG_CONFIG_HOME/tt/config.toml`)
2. The nearest `.tt.toml` at or above the project directory
3. `$TT_EDITOR`
4. A preset derived from `$VISUAL` / `$EDITOR`

```toml
# editor command template; {file}, {line}, {col} are substituted
editor = "code -g {file}:{line}"
```

Presets are built in for VS Code/Cursor, vim/nvim, JetBrains IDEs, Emacs, Helix,
and more — so often just having `$EDITOR` set is enough.

## Remote / devbox

The engine executes arbitrary test code, so it binds **loopback only** by
default. To observe an agent running tests on a sandboxed devbox:

```sh
# on the devbox
tt serve                         # listens on 127.0.0.1:7878

# on your laptop
ssh -L 7878:127.0.0.1:7878 devbox
tt connect 127.0.0.1:7878
```

To bind a non-loopback address you **must** pass `--token <secret>`; clients then
authenticate with that bearer token. Prefer SSH tunneling over exposing a port.

## MCP

`tt serve` (and the local engine) expose an MCP endpoint at `/mcp` with tools:
`list_tests`, `run_tests`, `rerun_failed`, `get_results`, `get_failure`,
`cancel_run`. An agent's natural loop is `run_tests` → `get_results` →
`get_failure` → fix → `rerun_failed`, all visible live in a connected TUI.

## Contributing an adapter

An adapter is one Go package implementing four methods
([`internal/adapter`](internal/adapter/adapter.go)):

- `Detect(dir)` — does this framework apply here, and where is it rooted?
- `Discover(dir)` — list tests without running them (emit `NodeDiscovered`).
- `Run(dir, selection)` — execute and stream normalized events.
- `Locate(nodeID)` — map a node to a source location.

Everything an adapter emits is in the normalized event vocabulary
([`internal/event`](internal/event/event.go)); nothing else in the system knows
about a specific framework. See the Go, Vitest, pytest, and Bun adapters for
worked examples with parser fixtures and real-runtime integration tests.

## Development

```sh
make build   # build ./bin/tt
make test    # go test ./...
make lint    # go vet + golangci-lint
```

See the [design spec](docs/superpowers/specs/2026-06-10-tt-test-runner-design.md)
and [implementation plan](docs/superpowers/plans/2026-06-10-tt-implementation-plan.md).

## License

[MIT](LICENSE) © 2026 Nick Fisher

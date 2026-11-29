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

- **Multiple frameworks** in one view: Go (`go test`), **Vitest**, **Jest**,
  **Playwright**, **pytest**, **Bun** (`bun test`), **Rust** (`cargo test`),
  and **JUnit 5** (Gradle and Maven).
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
| **Jest** | Jest config or Jest in `package.json` | Discovery via `--listTests`; live results with a bundled reporter. |
| **Playwright** | Playwright config or `@playwright/test` in `package.json` | Discovery via `--list`; live results with a bundled reporter, grouped by project. |
| **pytest** | `pytest.ini`/`conftest.py`/test files | Discovery via `--collect-only`; runs via the **`pytest-reportlog`** plugin. |
| **Bun** | `bun test` script, `[test]` in `bunfig.toml`, or `bun:test` imports in test files | Live native inspector events; native JUnit reconciles results lost at process exit. Requires Bun 1.3.5+. Selected/rerun-failed tests run their containing files. |
| **Rust** | `Cargo.toml` | Uses stable Cargo and libtest; discovers unit, integration, and documentation tests across workspace packages. |
| **JUnit 5** | Gradle build scripts or `pom.xml` with JUnit Platform dependencies or configuration | Gradle 8.3+ JUnit Platform tasks; Maven Surefire and Failsafe XML reports. Supports JVM Kotest engines. |

### Jest tests

Install Jest locally in your project and have Node.js on your PATH. No separate
reporter package is required. `tt` uses Jest's project configuration and lists
test files without running them. Suites and tests populate during execution,
with failure details and source locations where Jest provides them.
Selected tests and failed-test reruns use Jest's file and test-name filters.
Jest matches flattened test names case-insensitively. Tests with identical
titles in the same named hierarchy retain separate results, but Jest cannot
select them individually. The adapter rejects ambiguous filtered runs,
including names that differ only in case. Tested with Jest 30.

### Playwright tests

Install `@playwright/test` locally, have Node.js on your PATH, and install any
browsers the project needs. `tt` uses your Playwright configuration and discovers
tests without launching browsers. Projects, files, suites, and individual tests
appear in the tree with source locations. Test output and results stream during
execution; retries and expected failures follow Playwright's final outcomes.

Selected tests and failed-test reruns use Playwright's `--test-list` option,
which requires a recent Playwright version. `tt` rejects stale selections and
ambiguous title paths rather than silently running the wrong tests. Playwright
may also run project dependencies or repeated instances of the selected tests.
Tested with Playwright 1.65.1, including headless Chromium.

### pytest requires `pytest-reportlog`

The pytest adapter streams results via the
[`pytest-reportlog`](https://pypi.org/project/pytest-reportlog/) plugin, which
keeps node IDs consistent between discovery and execution:

```sh
pip install pytest-reportlog
```

If it's missing, `tt` shows a setup-error node explaining how to install it.

### Bun native tests

Install [Bun](https://bun.com/docs/installation) 1.3.5 or newer on your PATH, then
run `tt` in your project. No reporter package or npm install is required.

`tt` detects Bun projects by a `bun test` script in `package.json`, a `[test]`
section in `bunfig.toml`, or `bun:test` imports in test files. Using Bun only as
a package manager or to launch Vitest does not enable the Bun adapter.

- **Discovery:** Lists test files without executing them and honors `test.root`
  in `bunfig.toml`. Suites and individual tests populate during execution.
- **Live results:** Streams test outcomes and failure details through Bun's
  inspector and uses its JUnit report to recover missing results at exit.
- **Source navigation:** Tests declared in imported helpers appear under their
  owning test file while retaining their original source locations.
- **Configuration:** Existing Bun settings, plugins, and preloads remain in
  effect. `tt` does not modify project files.

**Limitations:** Running a selected test or suite, including rerunning failures,
executes its entire owning test file rather than filtering by test name.
Inspector incompatibilities and ambiguous or incomplete reporting appear as a
**Bun runtime** error instead of guessed results.

### Rust / Cargo tests

Install [Rust and Cargo](https://rustup.rs/) on your PATH, then run `tt` in a
Cargo project or workspace. No nightly compiler or third-party reporter is
required.

- Discovery compiles workspace test targets and lists tests without running
  their bodies. Listing and execution retain Cargo's workspace feature resolution.
- Tests are grouped by workspace package and target. Results stream as each
  test completes, including ignored tests and captured failure details.
- Individual test selection and failed-test reruns target the selected test.
- Source navigation is available for documentation tests, identifiable test
  declarations, and panic locations.

Tests run serially within each target so results can be attributed accurately
using stable libtest output. Testing requires native host targets; custom test
harnesses and configured Cargo runners are not supported.
If stable rustdoc cannot uniquely filter a documentation test, select the whole
documentation test target instead.

### JUnit Platform tests

`tt` prefers the project's Gradle or Maven wrapper and does not modify build
files.

- **Gradle:** Use Gradle 8.3 or later with `useJUnitPlatform()` on your test
  tasks. Discovery uses Gradle's test dry run and results stream from its test
  listener.
- **Maven:** `tt` compiles test classes without running them and discovers
  class candidates using the effective Surefire/Failsafe configuration. Test
  cases appear as each class completes and Maven writes its XML report. The
  Maven `test` lifecycle runs unit tests; `verify` also runs configured Failsafe
  integration tests. Use a JUnit Platform-capable Surefire/Failsafe version
  (2.22.2 or later) with XML reporting enabled.

Selected tests and failed-test reruns execute their containing class or spec.
Maven class filters apply across selected reactor projects and test executions;
ambiguous selections are rejected.

Source navigation works for Java and Kotlin test classes, uniquely identifiable
test methods and literal Kotest titles. When a declaration cannot be identified
uniquely, `tt` opens the containing class instead. Failure navigation prefers
project source locations from JVM stack traces.

Kotest on the JVM uses a JUnit Platform test engine. The same adapter can
receive its test results when Gradle uses JUnit Platform or Maven uses its
JUnit Platform provider. Maven projects need Surefire/Failsafe include patterns
that match their spec class names, for example `**/*Spec.java`.
If Jupiter and Kotest share a Maven project, align their JUnit Platform
dependencies using the JUnit BOM to avoid conflicting engine versions.
Kotest targets outside the JVM do not use this runner.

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

package bun

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Compile the additional native preload through the inspector before project
// preloads register file-loader plugins. Bun's module cache then evaluates it in
// the normal preload order, after project preloads and before test files, without
// sending adapter code through project transformations or changing their imports.
// Bun calls the JSC loader for every entrypoint, even when all imports are cached
// or extensionless paths bypass plugin dispatch. Observe before evaluation.
// Debugger probes and declarations share the ordered inspector socket, without
// calling project-controlled console methods or writing control data to stdout.
// Native hooks bracket execution with acknowledged inspector flush barriers.
const entrypointProbeID = 1

const entrypointObserver = `
  "use strict";
  const emit = function %[2]s(message) {
    return message;
  };
  const stringify = JSON.stringify;
  const prefix = %[1]q;
  const pending = new Map();
  const setPending = pending.set.bind(pending);
  const getPending = pending.get.bind(pending);
  const deletePending = pending.delete.bind(pending);
  const PromiseConstructor = Promise;
  const interval = setInterval;
  const clear = clearInterval;
  const jest = Bun.jest.bind(Bun);
  let sequence = 0;
  Object.defineProperty(globalThis, prefix, {value: id => {
    const release = getPending(id);
    if (release) {
      deletePending(id);
      release();
    }
  }});
  const flushInspector = () => new PromiseConstructor(resolve => {
    const id = ++sequence;
    const timer = interval(() => {}, 2147483647);
    setPending(id, () => {
      clear(timer);
      resolve();
    });
    emit(prefix + stringify("\u0000" + id));
  });
  let current;
  const report = (repeat = false) => {
    const main = Bun.main;
    if (main && (main !== current || repeat)) {
      current = main;
      emit(prefix + stringify(main));
    }
  };
  // Registered after project preloads, hence after their global teardown hooks.
  // Publish completion only once the preceding flush has actually resumed.
  jest().afterAll(async () => {
    await flushInspector();
    emit(prefix + stringify("\u0002"));
    return flushInspector();
  }, 2147483647);
  const loader = globalThis.Loader;
  const load = loader?.loadAndEvaluateModule;
  if (typeof load !== "function") {
    throw new Error("Bun entrypoint loader observation is unavailable");
  }
  const apply = Reflect.apply;
  let hooked;
  loader.loadAndEvaluateModule = function loadAndEvaluateModule() {
    const main = Bun.main;
    report(main === hooked);
    let hooks;
    if (main) {
      hooked = main;
      hooks = jest(main);
      hooks.beforeAll(flushInspector, 2147483647);
    }
    const evaluation = apply(load, this, arguments);
    if (hooks) evaluation.then(() => {
      // Append after project teardown, not before hooks registered by the file.
      hooks.afterAll(() => {
        emit(prefix + stringify("\u0001" + main));
        return flushInspector();
      }, 2147483647);
    }, () => {
      // The original evaluation promise still reports module load failures.
    });
    return evaluation;
  };
  report();
`

func entrypointProbeSymbol(prefix string) string {
	// Prefixes are internal ASCII identifiers with one trailing colon.
	return strings.TrimSuffix(prefix, ":") + "_emit"
}

func writeEntrypointObserver(dir, prefix string) (string, error) {
	// Bun excludes node_modules from native coverage even when test files are
	// included, so adapter instrumentation cannot change coverage thresholds.
	observerDir := filepath.Join(dir, "node_modules", "tt-bun-observer")
	if err := os.MkdirAll(observerDir, 0700); err != nil {
		return "", err
	}
	// Bun canonicalizes preload paths; compile under the same module-cache key.
	observerDir, err := filepath.EvalSymlinks(observerDir)
	if err != nil {
		return "", err
	}
	path := filepath.Join(observerDir, "observer.js")
	sourceURL := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
	source := fmt.Sprintf(entrypointObserver, prefix, entrypointProbeSymbol(prefix)) + "\n//# sourceURL=" + sourceURL
	contents := fmt.Sprintf("new Function(%q)();\n", source)
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		return "", err
	}
	return path, nil
}

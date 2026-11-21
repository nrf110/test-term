package bun

import (
	"strings"

	"github.com/nrf110/test-term/internal/event"
)

// The additional native preload runs after project preloads and before test files.
// Bun calls the JSC loader for every entrypoint, even when all imports are cached
// or extensionless paths bypass plugin dispatch. Observe before evaluation.
// Console metadata and declarations share the ordered inspector socket.
// Native hooks bracket execution with acknowledged inspector flush barriers.
const entrypointObserver = `(() => {
  const emit = console.debug.bind(console);
  const stringify = JSON.stringify;
  const prefix = %q;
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
})()`

// console.debug also writes stdout. Hide only our nonce-prefixed control records;
// all ordinary bytes remain live, including partial lines and prefix fragments.
func (r *inspectorRun) output(stream event.Stream, text string) {
	prefix := r.parser.ownerPrefix
	if stream != event.StreamStdout || prefix == "" {
		r.emit(event.Output("", stream, text))
		return
	}
	r.stdout += text
	for r.stdout != "" {
		if index := strings.Index(r.stdout, prefix); index >= 0 {
			if index > 0 {
				r.emit(event.Output("", stream, r.stdout[:index]))
				r.stdout = r.stdout[index:]
			}
			end := strings.IndexByte(r.stdout, '\n')
			if end < 0 {
				return
			}
			r.stdout = r.stdout[end+1:]
			continue
		}
		keep := 0
		for length := 1; length < len(prefix) && length <= len(r.stdout); length++ {
			if strings.HasSuffix(r.stdout, prefix[:length]) {
				keep = length
			}
		}
		end := len(r.stdout) - keep
		if end > 0 {
			r.emit(event.Output("", stream, r.stdout[:end]))
		}
		r.stdout = r.stdout[end:]
		return
	}
}

func (r *inspectorRun) flushOutput() {
	if r.stdout != "" && !strings.HasPrefix(r.stdout, r.parser.ownerPrefix) {
		r.emit(event.Output("", event.StreamStdout, r.stdout))
	}
	r.stdout = ""
}

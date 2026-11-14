package bun

import (
	"strings"

	"github.com/nrf110/test-term/internal/event"
)

// Install before Inspector.initialized, hence before project preloads/plugins.
// Bun calls the JSC loader for every entrypoint, even when all imports are cached
// or extensionless paths bypass plugin dispatch. Observe before evaluation.
// Console metadata and declarations share the ordered inspector socket.
const entrypointObserver = `(() => {
  const emit = console.debug.bind(console);
  const stringify = JSON.stringify;
  let current;
  const report = () => {
    const main = Bun.main;
    if (main && main !== current) {
      current = main;
      emit(%q + stringify(main));
    }
  };
  const loader = globalThis.Loader;
  const load = loader?.loadAndEvaluateModule;
  if (typeof load !== "function") {
    throw new Error("Bun entrypoint loader observation is unavailable");
  }
  const apply = Reflect.apply;
  loader.loadAndEvaluateModule = function loadAndEvaluateModule() {
    report();
    return apply(load, this, arguments);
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

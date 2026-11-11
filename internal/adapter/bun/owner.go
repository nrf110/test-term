package bun

import (
	"strings"

	"github.com/nrf110/test-term/internal/event"
)

// Install before Inspector.initialized, hence before project preloads/plugins.
// Returning undefined leaves resolution to subsequent plugins and Bun itself.
// Console notifications share the TestReporter socket, so entrypoint ownership
// cannot race declaration messages as a separate stdout/stderr channel would.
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
  const plugin = Bun.plugin;
  const clearAll = plugin.clearAll;
  const apply = Reflect.apply;
  const install = () => plugin({name: "tt-entrypoints", setup(build) {
    build.onResolve({filter: /.*/}, report);
    // Bun skips file-plugin dispatch for dot-free extensionless paths.
    build.onResolve({filter: /^test$/, namespace: "bun"}, report);
  }});
  // Clear project hooks normally, then restore only our passive observer.
  plugin.clearAll = function clearAllPlugins() {
    const result = apply(clearAll, this, arguments);
    install();
    return result;
  };
  install();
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

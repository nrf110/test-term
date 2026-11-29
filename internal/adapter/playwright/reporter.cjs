const fs = require('node:fs');
const {StringDecoder} = require('node:string_decoder');

function send(type, data = {}) {
  fs.writeSync(1, '\x1eTEST_TERM_PLAYWRIGHT\t' + JSON.stringify({type, ...data}) + '\n');
}

function location(loc) {
  return loc && {file: loc.file, line: loc.line, col: loc.column};
}

function errors(result) {
  return (result.errors || []).map(error => ({message: error.stack || error.message || error.value, location: location(error.location)}));
}

function outcomeErrors(test, status, result) {
  if (status === 'unexpected') {
    for (let i = test.results.length - 1; i >= 0; i--) {
      const attempt = test.results[i];
      if (attempt.status !== 'skipped' && attempt.status !== 'interrupted' && attempt.status !== test.expectedStatus) {
        return errors(attempt);
      }
    }
  }
  return result ? errors(result) : [];
}

module.exports = class TestTermReporter {
  constructor() {
    this.outputDecoders = new Map();
  }

  onBegin(_config, suite) {
    this.tests = suite.allTests();
    for (const test of this.tests) {
      send('discover', {id: test.id, path: test.titlePath().slice(1), location: location(test.location), repeat: test.repeatEachIndex});
    }
    send('begin');
  }

  onTestBegin(test) {
    this.flushOutput(test.id);
    send('start', {id: test.id});
  }

  onTestEnd(test, result) {
    this.flushOutput(test.id);
    const status = test.outcome();
    send('result', {id: test.id, status, duration: Math.max(0, result.duration), errors: outcomeErrors(test, status, result)});
  }

  onStdOut(chunk, test) {
    this.output(chunk, test, 'stdout');
  }

  onStdErr(chunk, test) {
    this.output(chunk, test, 'stderr');
  }

  output(chunk, test, stream) {
    const id = test?.id;
    let decoders = this.outputDecoders.get(id);
    let decoder = decoders?.get(stream);
    if (typeof chunk === 'string') {
      const text = (decoder?.end() || '') + chunk;
      decoders?.delete(stream);
      send('output', {id, stream, text});
    } else {
      if (!decoders) {
        this.outputDecoders.set(id, decoders = new Map());
      }
      if (!decoder) {
        decoders.set(stream, decoder = new StringDecoder('utf8'));
      }
      const text = decoder.write(chunk);
      if (text) send('output', {id, stream, text});
    }
  }

  flushOutput(id) {
    const decoders = this.outputDecoders.get(id);
    if (!decoders) return;
    for (const [stream, decoder] of decoders) {
      const text = decoder.end();
      if (text) send('output', {id, stream, text});
    }
    this.outputDecoders.delete(id);
  }

  onError(error) {
    send('error', {errors: [{message: error.stack || error.message || error.value, location: location(error.location)}]});
  }

  onEnd(result) {
    for (const id of this.outputDecoders.keys()) this.flushOutput(id);
    if (this.tests && !process.argv.includes('--list')) {
      for (const test of this.tests) {
        const attempts = test.results;
        const last = attempts[attempts.length - 1];
        const status = test.outcome();
        send('result', {id: test.id, status, duration: attempts.reduce((sum, attempt) => sum + Math.max(0, attempt.duration), 0), errors: outcomeErrors(test, status, last)});
      }
    }
    send('end', {status: result.status});
  }
};

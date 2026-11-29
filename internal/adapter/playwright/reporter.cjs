const fs = require('node:fs');

function send(type, data = {}) {
  fs.writeSync(1, '\x1eTEST_TERM_PLAYWRIGHT\t' + JSON.stringify({type, ...data}) + '\n');
}

function location(loc) {
  return loc && {file: loc.file, line: loc.line, col: loc.column};
}

function errors(result) {
  return (result.errors || []).map(error => ({message: error.stack || error.message || error.value, location: location(error.location)}));
}

module.exports = class TestTermReporter {
  onBegin(_config, suite) {
    this.tests = suite.allTests();
    for (const test of this.tests) {
      send('discover', {id: test.id, path: test.titlePath().slice(1), location: location(test.location), repeat: test.repeatEachIndex});
    }
    send('begin');
  }

  onTestBegin(test) {
    send('start', {id: test.id});
  }

  onTestEnd(test, result) {
    send('result', {id: test.id, status: test.outcome(), duration: result.duration, errors: errors(result)});
  }

  onStdOut(chunk, test) {
    send('output', {id: test?.id, stream: 'stdout', text: chunk.toString()});
  }

  onStdErr(chunk, test) {
    send('output', {id: test?.id, stream: 'stderr', text: chunk.toString()});
  }

  onError(error) {
    send('error', {errors: [{message: error.stack || error.message || error.value, location: location(error.location)}]});
  }

  onEnd(result) {
    if (this.tests && !process.argv.includes('--list')) {
      for (const test of this.tests) {
        const attempts = test.results;
        const last = attempts[attempts.length - 1];
        send('result', {id: test.id, status: test.outcome(), duration: attempts.reduce((sum, attempt) => sum + attempt.duration, 0), errors: last ? errors(last) : []});
      }
    }
    send('end', {status: result.status});
  }
};

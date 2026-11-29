const fs = require('node:fs');

function send(type, data = {}) {
  fs.writeSync(1, '\x1eTEST_TERM_JEST\t' + JSON.stringify({type, ...data}) + '\n');
}

function assertion(result) {
  return {
    title: result.title,
    ancestors: result.ancestorTitles,
    location: result.location,
    status: result.status,
    duration: result.duration,
    messages: result.failureMessages,
  };
}

module.exports = class TestTermReporter {
  onRunStart() {
    send('runStart');
  }

  onTestFileStart(test) {
    send('fileStart', {file: test.path});
  }

  onTestCaseStart(test, info) {
    send('caseStart', {file: test.path, assertion: assertion(info)});
  }

  onTestCaseResult(test, result) {
    send('caseResult', {file: test.path, assertion: assertion(result)});
  }

  onTestFileResult(test, result) {
    send('fileResult', {
      file: test.path,
      assertions: result.testResults.map(assertion),
      messages: result.testExecError ? [result.failureMessage || result.testExecError.stack || result.testExecError.message] : [],
      console: (result.console || []).map(entry => ({type: entry.type, message: entry.message})),
      duration: result.perfStats.runtime,
    });
  }
  onRunComplete(_contexts, result) {
    const snapshot = result.snapshot;
    const errors = [];
    if (snapshot.failure) {
      if (snapshot.unchecked) {
        errors.push(`Jest reported ${snapshot.unchecked} obsolete snapshot(s)`);
        for (const {filePath, keys} of snapshot.uncheckedKeysByFile || []) {
          errors.push(`${filePath}: ${keys.join(', ')}`);
        }
      }
      if (snapshot.filesRemoved) {
        errors.push(`Jest reported ${snapshot.filesRemoved} obsolete snapshot file(s)`);
        errors.push(...(snapshot.filesRemovedList || []));
      }
    }
    send('runComplete', {
      failed: result.numFailedTests > 0 || result.numFailedTestSuites > 0 || result.snapshot.failure,
      interrupted: result.wasInterrupted,
      snapshotError: errors.join('\n'),
    });
  }
};

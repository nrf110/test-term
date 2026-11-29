//go:build unix

package playwright

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nrf110/test-term/internal/adapter"
	"github.com/nrf110/test-term/internal/event"
)

func TestRealPlaywrightCancellationStopsWebServer(t *testing.T) {
	t.Run("running test", func(t *testing.T) {
		testCancellationStopsWebServer(t, "")
	})
	t.Run("slow teardown", func(t *testing.T) {
		testCancellationStopsWebServer(t, `test.afterAll(async () => { await new Promise(resolve => setTimeout(resolve, 4000)); });`)
	})
}

func testCancellationStopsWebServer(t *testing.T, extraSpec string) {
	t.Helper()
	dir := realPlaywrightProject(t)
	files := map[string]string{
		"playwright.config.cjs": `module.exports = {
  workers: 1,
  timeout: 60_000,
  webServer: {
    command: 'exec node server.cjs',
    wait: {stdout: /READY/},
    gracefulShutdown: {signal: 'SIGTERM', timeout: 1000},
  },
};`,
		"server.cjs": `const fs = require('node:fs');
const server = require('node:net').createServer(socket => {
  socket.once('data', data => { if (data.toString() === 'stop') process.exit(0); });
});
process.on('SIGTERM', () => {
  server.close(() => {
    fs.writeFileSync('stopped', '');
    process.exit(0);
  });
});
server.listen(0, '127.0.0.1', () => {
  fs.writeFileSync('address', '127.0.0.1:' + server.address().port);
  console.log('READY');
});`,
		"sample.spec.cjs": `const {test} = require('@playwright/test');
test('running', async () => {
  console.log('TEST_RUNNING');
  await new Promise(resolve => setTimeout(resolve, 60_000));
});` + "\n" + extraSpec,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	addressFile := filepath.Join(dir, "address")
	t.Cleanup(func() {
		// Stop a leaked server even if this regression fails.
		if address, err := os.ReadFile(addressFile); err == nil {
			if conn, err := net.DialTimeout("tcp", string(address), time.Second); err == nil {
				_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
				_, _ = conn.Write([]byte("stop"))
				_ = conn.Close()
			}
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	running := false
	err := New().Run(ctx, dir, adapter.Selection{}, func(e event.Event) {
		if e.Type == event.TypeOutput {
			t.Log(e.Text)
			if strings.Contains(e.Text, "TEST_RUNNING") {
				running = true
				cancel()
			}
		}
	})
	if !running || !errors.Is(err, context.Canceled) {
		t.Fatalf("test did not run and cancel: running=%t, err=%v", running, err)
	}
	address, err := os.ReadFile(addressFile)
	if err != nil {
		t.Fatal(err)
	}
	if conn, err := net.DialTimeout("tcp", string(address), time.Second); err == nil {
		_ = conn.Close()
		t.Fatal("web server still listening after cancellation")
	}
	if _, err := os.Stat(filepath.Join(dir, "stopped")); err != nil {
		t.Fatalf("web server did not shut down gracefully: %v", err)
	}
}

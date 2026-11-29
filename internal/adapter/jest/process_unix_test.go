//go:build unix

package jest

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"testing"
	"time"
)

func TestInheritedOutputPipeWaitIsBounded(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", "sleep 30 & echo ready")
	configureCancellation(cmd)
	var output bytes.Buffer
	cmd.Stdout = &output
	start := time.Now()
	err := cmd.Run()
	if cmd.Process != nil {
		_ = cmd.Cancel()
	}
	if !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("expected pipe wait timeout, got %v", err)
	}
	if time.Since(start) >= 5*time.Second || output.String() != "ready\n" {
		t.Fatalf("pipe wait not bounded or output lost: %s, %q", time.Since(start), output.String())
	}
}

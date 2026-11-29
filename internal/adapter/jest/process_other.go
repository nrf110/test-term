//go:build !unix

package jest

import (
	"os/exec"
	"time"
)

func configureCancellation(cmd *exec.Cmd) {
	cmd.WaitDelay = 2 * time.Second
}

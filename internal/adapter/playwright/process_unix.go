//go:build unix

package playwright

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func configureCancellation(cmd *exec.Cmd) func() {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Playwright starts browsers and web servers in separate process groups.
	// Let its interrupt handlers clean up, including a second interrupt to
	// abandon stuck teardown, before exec resorts to killing the runner.
	cmd.WaitDelay = 5 * time.Second
	var interrupt *time.Timer
	done := make(chan struct{})
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		if err == nil {
			interrupt = time.AfterFunc(2*time.Second, func() {
				_ = cmd.Process.Signal(os.Interrupt)
				close(done)
			})
		}
		return err
	}
	return func() {
		if interrupt != nil && !interrupt.Stop() {
			<-done
		}
	}
}

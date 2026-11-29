//go:build !unix

package playwright

import "os/exec"

func configureCancellation(cmd *exec.Cmd) func() { return func() {} }

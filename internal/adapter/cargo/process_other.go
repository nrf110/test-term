//go:build !unix

package cargo

import "os/exec"

func configureCancellation(_ *exec.Cmd) {}

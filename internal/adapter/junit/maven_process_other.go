//go:build !unix

package junit

import "os/exec"

func configureMavenCancellation(*exec.Cmd) {}

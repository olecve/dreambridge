//go:build linux

package main

import (
	"os/exec"
	"syscall"
)

// prepareChild asks Linux to send SIGKILL to sd-server when dreambridge
// dies, even after a crash.
func prepareChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}

func ownChild(*exec.Cmd) (func(), error) { return func() {}, nil }

//go:build !windows

package main

import (
	"os"
	"syscall"
)

func interruptProcess(p *os.Process) error {
	return p.Signal(syscall.SIGTERM)
}

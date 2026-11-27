//go:build windows

package main

import "os"

// Windows has no SIGTERM for console processes started this way, so the
// child is killed directly.
func interruptProcess(p *os.Process) error {
	return p.Kill()
}

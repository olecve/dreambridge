//go:build windows

package main

import "syscall"

const stillActive = 259 // STILL_ACTIVE exit code

// processAlive reports whether a process with this PID is running.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}

const processQueryLimitedInformation = 0x1000

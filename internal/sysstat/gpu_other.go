//go:build !linux && !darwin && !windows

package sysstat

type gpuState struct{}

func (gpuState) close() {}

func (gpuState) read() []GPU { return nil }

func modelMemory() (string, uint64) { return "", 0 }

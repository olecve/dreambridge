//go:build !linux && !darwin && !windows

package sysstat

type gpuState struct{}

func (gpuState) read() []GPU { return nil }

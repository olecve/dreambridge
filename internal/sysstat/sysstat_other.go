//go:build !linux && !darwin && !windows

package sysstat

func (s *Sampler) systemCPU() (float64, error) { return 0, ErrUnsupported }

func memory() (uint64, uint64, error) { return 0, 0, ErrUnsupported }

func (s *Sampler) process(int) (float64, uint64, error) { return 0, 0, ErrUnsupported }

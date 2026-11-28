//go:build !linux && !darwin && !windows

package sysstat

func readPower() Power { return Power{Percent: -1} }

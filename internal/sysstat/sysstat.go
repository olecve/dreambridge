// Package sysstat reads CPU and memory use of the whole system and of one
// process (sd-server), for the dashboard. It uses only the standard library:
// /proc on Linux, kernel32 on Windows, and sysctl, vm_stat and ps on macOS.
package sysstat

import (
	"errors"
	"time"
)

// Sample is one reading.
type Sample struct {
	// CPU is the whole system's CPU use, 0–100 %.
	CPU float64
	// MemUsed and MemTotal are physical memory in bytes.
	MemUsed, MemTotal uint64

	// Process fields are set when ProcOK is true.
	ProcOK bool
	// ProcCPU is the process's CPU use in % of one core; it goes above 100
	// when the process uses several cores.
	ProcCPU float64
	ProcRSS uint64 // resident memory in bytes
}

// ErrUnsupported is returned on platforms without an implementation.
var ErrUnsupported = errors.New("system stats are not supported on this platform")

// Sampler takes readings. CPU use is measured between two calls, so the
// first reading reports 0 CPU on platforms that count CPU time. A Sampler
// must not be used from several goroutines at once.
type Sampler struct {
	// System CPU time counters from the last call (Linux, Windows).
	prevBusy, prevTotal uint64
	haveSys             bool

	// Process counters from the last call.
	prevPID     int
	prevProcCPU time.Duration
	prevWall    time.Time
}

// Sample reads system stats, and the stats of pid when pid > 0. A failure to
// read the process (for example because it exited) leaves ProcOK false and
// is not an error.
func (s *Sampler) Sample(pid int) (Sample, error) {
	var out Sample
	cpu, err := s.systemCPU()
	if err != nil {
		return out, err
	}
	out.CPU = clamp(cpu, 0, 100)
	if out.MemUsed, out.MemTotal, err = memory(); err != nil {
		return out, err
	}
	if pid > 0 {
		if cpu, rss, err := s.process(pid); err == nil {
			out.ProcOK, out.ProcCPU, out.ProcRSS = true, max(cpu, 0), rss
		}
	}
	return out, nil
}

// cpuDelta turns cumulative busy/total counters into a percentage since the
// previous call.
func (s *Sampler) cpuDelta(busy, total uint64) float64 {
	defer func() { s.prevBusy, s.prevTotal, s.haveSys = busy, total, true }()
	if !s.haveSys || total <= s.prevTotal || busy < s.prevBusy {
		return 0
	}
	return float64(busy-s.prevBusy) / float64(total-s.prevTotal) * 100
}

// procDelta turns a process's cumulative CPU time into % of one core since
// the previous call for the same pid.
func (s *Sampler) procDelta(pid int, cpu time.Duration) float64 {
	now := time.Now()
	defer func() { s.prevPID, s.prevProcCPU, s.prevWall = pid, cpu, now }()
	if s.prevPID != pid || s.prevWall.IsZero() || cpu < s.prevProcCPU {
		return 0
	}
	wall := now.Sub(s.prevWall)
	if wall <= 0 {
		return 0
	}
	return float64(cpu-s.prevProcCPU) / float64(wall) * 100
}

func clamp(v, lo, hi float64) float64 { return min(max(v, lo), hi) }

package main

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/olecve/dreambridge/internal/sysstat"
)

// How often a monitor line is logged. During a generation the readings
// change fast, and the last line before a crash of the whole computer is
// the one that matters.
const (
	monitorBusyEvery = 5 * time.Second
	monitorIdleEvery = 30 * time.Second
)

// generating counts running generations, for the monitor's pace.
var generating atomic.Int32

// monitor logs CPU, memory, power and GPU readings until ctx ends: at every
// check while a generation runs, otherwise when the idle interval passed.
func (r *bridge) monitor(ctx context.Context, busyEvery, idleEvery time.Duration) {
	defer close(r.monitorDone)
	var sys sysstat.Sampler
	var gpus sysstat.GPUSampler
	sys.Sample(0) // CPU use is measured between two readings
	gpus.Read()
	tick := time.NewTicker(busyEvery)
	defer tick.Stop()
	var last time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if generating.Load() == 0 && time.Since(last) < idleEvery {
			continue
		}
		last = time.Now()
		r.log.Info("monitor", monitorAttrs(&sys, &gpus, r.Status().PID)...)
	}
}

// monitorAttrs turns one round of readings into log attributes.
func monitorAttrs(sys *sysstat.Sampler, gpus *sysstat.GPUSampler, pid int) []any {
	var attrs []any
	if s, err := sys.Sample(pid); err == nil {
		attrs = append(attrs, "cpu", fmt.Sprintf("%.0f%%", s.CPU),
			"memory", fmt.Sprintf("%.1f/%.1fGB", float64(s.MemUsed)/(1<<30), float64(s.MemTotal)/(1<<30)))
		if s.ProcOK {
			attrs = append(attrs, "sd_server", fmt.Sprintf("%.1fGB,%.0f%%cpu", float64(s.ProcRSS)/(1<<30), s.ProcCPU))
		}
	}
	if p := sysstat.ReadPower(); p.Known {
		src := "AC"
		if p.OnBattery {
			src = "battery"
		}
		attrs = append(attrs, "power", fmt.Sprintf("%s,%d%%", src, p.Percent))
	}
	if generating.Load() > 0 {
		attrs = append(attrs, "generating", true)
	}
	for i, g := range gpus.Read() {
		attrs = append(attrs, fmt.Sprintf("gpu%d", i), gpuSummary(g))
	}
	return attrs
}

// gpuSummary is one GPU's readings in a compact form for the log.
func gpuSummary(g sysstat.GPU) string {
	parts := []string{g.Name}
	if g.Busy >= 0 {
		parts = append(parts, fmt.Sprintf("%.0f%%", g.Busy))
	}
	if g.MemUsed > 0 {
		m := fmt.Sprintf("%.1fGB", float64(g.MemUsed)/(1<<30))
		if g.MemTotal > 0 {
			m = fmt.Sprintf("%.1f/%.1fGB", float64(g.MemUsed)/(1<<30), float64(g.MemTotal)/(1<<30))
		}
		parts = append(parts, m)
	}
	if g.TempC >= 0 {
		parts = append(parts, fmt.Sprintf("%.0fC", g.TempC))
	}
	if g.PowerW >= 0 {
		parts = append(parts, fmt.Sprintf("%.0fW", g.PowerW))
	}
	return strings.Join(parts, " ")
}

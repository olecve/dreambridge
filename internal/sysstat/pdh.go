package sysstat

import (
	"regexp"
	"strings"
)

// Parsing of Windows GPU performance counter instances. It is plain text
// work, kept out of gpu_windows.go so it is tested on every system.

var (
	engineRe = regexp.MustCompile(`luid_(0x[0-9a-fA-F]+_0x[0-9a-fA-F]+)_phys_(\d+)_eng_(\d+)`)
	luidRe   = regexp.MustCompile(`luid_(0x[0-9a-fA-F]+_0x[0-9a-fA-F]+)`)
)

// engineInstance splits "pid_1_luid_0x00000000_0x0000D1B2_phys_0_eng_3_engtype_3D"
// into the adapter's LUID and the engine ("0_3": physical adapter 0,
// engine 3).
func engineInstance(name string) (luid, engine string) {
	m := engineRe.FindStringSubmatch(name)
	if m == nil {
		return "", ""
	}
	return strings.ToLower(m[1]), m[2] + "_" + m[3]
}

func luidOf(name string) string {
	m := luidRe.FindStringSubmatch(name)
	if m == nil {
		return ""
	}
	return strings.ToLower(m[1])
}

// adapterLoad turns "GPU Engine(*)\Utilization Percentage" values, one per
// process and engine, into each adapter's load: the processes' sum for
// each engine, then the busiest engine, as Task Manager shows it. Engines
// of the same type (two copy engines, say) are not added together.
func adapterLoad(counters map[string]float64) map[string]float64 {
	perEngine := map[string]map[string]float64{} // luid → engine → %
	for name, v := range counters {
		luid, eng := engineInstance(name)
		if luid == "" {
			continue
		}
		if perEngine[luid] == nil {
			perEngine[luid] = map[string]float64{}
		}
		perEngine[luid][eng] += v
	}
	out := map[string]float64{}
	for luid, engines := range perEngine {
		load := 0.0
		for _, v := range engines {
			load = max(load, min(v, 100))
		}
		out[luid] = load
	}
	return out
}

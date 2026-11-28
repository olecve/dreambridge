package sysstat

import (
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// drmDir is /sys/class/drm; tests replace it.
var drmDir = "/sys/class/drm"

type gpuState struct{}

func (gpuState) close() {}

// read uses the amdgpu driver's sysfs files: load, memory, temperature and
// power. Other drivers expose less; whatever exists is shown.
func (gpuState) read() []GPU {
	cards, _ := filepath.Glob(filepath.Join(drmDir, "card[0-9]*"))
	sort.Strings(cards)
	var out []GPU
	for _, card := range cards {
		if strings.Contains(filepath.Base(card), "-") {
			continue // connectors like card0-HDMI-A-1
		}
		dev := filepath.Join(card, "device")
		g := newGPU(gpuName(dev, filepath.Base(card)))
		if v, err := strconv.ParseFloat(readTrim(filepath.Join(dev, "gpu_busy_percent")), 64); err == nil {
			g.Busy = v
		}
		g.MemUsed, _ = strconv.ParseUint(readTrim(filepath.Join(dev, "mem_info_vram_used")), 10, 64)
		g.MemTotal, _ = strconv.ParseUint(readTrim(filepath.Join(dev, "mem_info_vram_total")), 10, 64)
		if hw, _ := filepath.Glob(filepath.Join(dev, "hwmon", "hwmon*")); len(hw) > 0 {
			if v, err := strconv.ParseFloat(readTrim(filepath.Join(hw[0], "temp1_input")), 64); err == nil {
				g.TempC = v / 1000 // millidegrees
			}
			for _, f := range []string{"power1_average", "power1_input"} {
				if v, err := strconv.ParseFloat(readTrim(filepath.Join(hw[0], f)), 64); err == nil {
					g.PowerW = v / 1e6 // microwatts
					break
				}
			}
		}
		if g.Known() {
			out = append(out, g)
		}
	}
	return out
}

func gpuName(dev, fallback string) string {
	if n := readTrim(filepath.Join(dev, "product_name")); n != "" {
		return n
	}
	if v := readTrim(filepath.Join(dev, "vendor")); v != "" {
		return fallback + " (" + map[string]string{"0x1002": "AMD", "0x10de": "NVIDIA", "0x8086": "Intel"}[v] + ")"
	}
	return fallback
}

// modelMemory reads the dedicated memory of the amdgpu cards; other
// drivers do not report it here.
func modelMemory() (string, uint64) { return biggestGPU(gpuState{}.read()) }

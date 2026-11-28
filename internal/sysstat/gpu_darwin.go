package sysstat

import (
	"regexp"
	"strconv"
	"strings"
)

type gpuState struct{}

func (gpuState) close() {}

var (
	ioregModel = regexp.MustCompile(`"model" = "([^"]+)"`)
	ioregBusy  = regexp.MustCompile(`"Device Utilization %"=(\d+)`)
	ioregMem   = regexp.MustCompile(`"In use system memory"=(\d+)`)
)

// read uses the accelerator statistics macOS publishes in the I/O registry.
// Apple GPUs share system memory, so there is no dedicated total.
func (gpuState) read() []GPU {
	out, err := run("ioreg", "-r", "-d", "1", "-w", "0", "-c", "IOAccelerator")
	if err != nil {
		return nil
	}
	return parseIoreg(string(out))
}

func parseIoreg(out string) []GPU {
	busy := ioregBusy.FindAllStringSubmatch(out, -1)
	if len(busy) == 0 {
		return nil
	}
	models := ioregModel.FindAllStringSubmatch(out, -1)
	mems := ioregMem.FindAllStringSubmatch(out, -1)
	var gpus []GPU
	for i, b := range busy {
		name := "GPU"
		if i < len(models) {
			name = models[i][1]
		}
		g := newGPU(name)
		g.Busy, _ = strconv.ParseFloat(b[1], 64)
		if i < len(mems) {
			g.MemUsed, _ = strconv.ParseUint(mems[i][1], 10, 64)
		}
		gpus = append(gpus, g)
	}
	return gpus
}

// vramLine matches system_profiler's "VRAM (Total): 4 GB" and
// "VRAM (Dynamic, Max): 1536 MB".
var vramLine = regexp.MustCompile(`^VRAM \([^)]*\):\s*(\d+)\s*(MB|GB)`)

// modelMemory reads the GPUs from system_profiler. Apple Silicon GPUs
// share system memory; Metal lets one process use about two thirds of it.
func modelMemory() (string, uint64) {
	out, err := run("system_profiler", "SPDisplaysDataType")
	if err != nil {
		return "", 0
	}
	_, ram, _ := memory()
	return parseDisplays(string(out), ram)
}

func parseDisplays(out string, ram uint64) (string, uint64) {
	var gs []GPU
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if name, ok := strings.CutPrefix(line, "Chipset Model:"); ok {
			gs = append(gs, GPU{Name: strings.TrimSpace(name)})
			continue
		}
		if m := vramLine.FindStringSubmatch(line); m != nil && len(gs) > 0 {
			n, _ := strconv.ParseUint(m[1], 10, 64)
			if m[2] == "GB" {
				n *= 1024
			}
			gs[len(gs)-1].MemTotal = n << 20
		}
	}
	for _, g := range gs {
		if g.MemTotal == 0 && strings.HasPrefix(g.Name, "Apple") && ram > 0 {
			return g.Name, ram / 3 * 2
		}
	}
	// An Intel GPU's VRAM is a share of system memory, but macOS reports
	// it as its limit, so it counts here even below minDedicated.
	var name string
	var best uint64
	for _, g := range gs {
		if g.MemTotal > best {
			name, best = g.Name, g.MemTotal
		}
	}
	return name, best
}

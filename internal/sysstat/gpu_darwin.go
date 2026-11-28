package sysstat

import (
	"regexp"
	"strconv"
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

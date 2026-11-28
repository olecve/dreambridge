package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

// gpuDevice is a Vulkan device as sd-server sees it.
type gpuDevice struct {
	Backend    string // sd-server backend name, like "vulkan0"
	Name       string // "AMD Radeon(TM) Graphics"
	Integrated bool   // shares memory with the CPU (uma: 1)
}

// ggml prints each Vulkan device at startup:
//
//	ggml_vulkan: 0 = AMD Radeon(TM) Graphics (AMD proprietary driver) | uma: 1 | ...
var vulkanDeviceRe = regexp.MustCompile(`ggml_vulkan: (\d+) = (.+?) \([^)]*\) \| uma: (\d)`)

// parseVulkanDevices reads ggml's Vulkan device lines.
func parseVulkanDevices(out string) []gpuDevice {
	var devs []gpuDevice
	for _, m := range vulkanDeviceRe.FindAllStringSubmatch(out, -1) {
		devs = append(devs, gpuDevice{Backend: "vulkan" + m[1], Name: strings.TrimSpace(m[2]), Integrated: m[3] == "1"})
	}
	return devs
}

var errNoIntegratedGPU = errors.New("no integrated GPU found: this computer has no built-in GPU that sd-server can use with Vulkan")

var (
	igpuMu    sync.Mutex
	igpuCache = map[string]gpuDevice{} // by sd-server binary
)

// integratedGPU asks sd-server which Vulkan device is the integrated GPU.
// The device numbers differ between computers, so they are not guessed.
func integratedGPU(bin string) (gpuDevice, error) {
	igpuMu.Lock()
	defer igpuMu.Unlock()
	if d, ok := igpuCache[bin]; ok {
		return d, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--list-devices").CombinedOutput()
	if err != nil && len(out) == 0 {
		return gpuDevice{}, fmt.Errorf("cannot list sd-server's devices: %w", err)
	}
	for _, d := range parseVulkanDevices(string(out)) {
		if d.Integrated {
			igpuCache[bin] = d
			return d, nil
		}
	}
	return gpuDevice{}, errNoIntegratedGPU
}

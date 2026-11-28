package main

import "testing"

func TestParseVulkanDevices(t *testing.T) {
	// From sd-server's output on a laptop with a built-in and a dedicated AMD GPU.
	out := `ggml_vulkan: Found 2 Vulkan devices:
ggml_vulkan: 0 = AMD Radeon(TM) Graphics (AMD proprietary driver) | uma: 1 | rebar: 1 | fp16: 1 | bf16: 0 | fp4: 0 | warp size: 32 | shared memory: 32768 | int dot: 1 | matrix cores: none
ggml_vulkan: 1 = AMD Radeon RX 6800S (AMD proprietary driver) | uma: 0 | rebar: 1 | fp16: 1 | bf16: 0 | fp4: 0 | warp size: 32 | shared memory: 32768 | int dot: 1 | matrix cores: none
load_backend: loaded Vulkan backend from ggml-vulkan.dll
Vulkan0	AMD Radeon(TM) Graphics
Vulkan1	AMD Radeon RX 6800S
CPU	AMD Ryzen 7 6800HS`
	devs := parseVulkanDevices(out)
	if len(devs) != 2 {
		t.Fatalf("devices %+v", devs)
	}
	if d := devs[0]; d.Backend != "vulkan0" || d.Name != "AMD Radeon(TM) Graphics" || !d.Integrated {
		t.Errorf("device 0 %+v", d)
	}
	if d := devs[1]; d.Backend != "vulkan1" || d.Name != "AMD Radeon RX 6800S" || d.Integrated {
		t.Errorf("device 1 %+v", d)
	}
	if devs := parseVulkanDevices("MTL0\tApple M3\nCPU\tApple M3"); len(devs) != 0 {
		t.Errorf("a Mac has no Vulkan devices: %+v", devs)
	}
}

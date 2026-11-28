package sysstat

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadGPULinuxAmdgpu(t *testing.T) {
	dir := t.TempDir()
	old := drmDir
	drmDir = dir
	defer func() { drmDir = old }()
	w := func(rel, v string) {
		p := filepath.Join(dir, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(v+"\n"), 0o644)
	}
	w("card1/device/gpu_busy_percent", "97")
	w("card1/device/mem_info_vram_used", "6442450944")
	w("card1/device/mem_info_vram_total", "8589934592")
	w("card1/device/product_name", "AMD Radeon RX 6800S")
	w("card1/device/hwmon/hwmon3/temp1_input", "81000")
	w("card1/device/hwmon/hwmon3/power1_average", "92000000")
	os.MkdirAll(filepath.Join(dir, "card1-eDP-1"), 0o755)
	gpus := gpuState{}.read()
	if len(gpus) != 1 {
		t.Fatalf("gpus %+v", gpus)
	}
	g := gpus[0]
	if g.Name != "AMD Radeon RX 6800S" || g.Busy != 97 || g.MemUsed != 6<<30 || g.MemTotal != 8<<30 || g.TempC != 81 || g.PowerW != 92 {
		t.Fatalf("gpu %+v", g)
	}
}

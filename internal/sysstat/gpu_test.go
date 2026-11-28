package sysstat

import (
	"testing"
	"time"
)

// TestGPURead reads the real GPUs of the machine running the test. CI
// machines may have none; the test checks that reading never fails badly
// and that values are sane.
func TestGPURead(t *testing.T) {
	var s GPUSampler
	s.Read()
	time.Sleep(200 * time.Millisecond)
	for _, g := range s.Read() {
		if g.Busy > 100 || (g.MemTotal > 0 && g.MemUsed > g.MemTotal*2) {
			t.Errorf("odd reading %+v", g)
		}
		t.Logf("gpu %+v", g)
	}
}

func TestBiggestGPU(t *testing.T) {
	gs := []GPU{
		{Name: "integrated", MemTotal: 512 << 20}, // a reserve, not its limit
		{Name: "dedicated", MemTotal: 8 << 30},
		{Name: "small", MemTotal: 2 << 30},
	}
	if name, mem := biggestGPU(gs); name != "dedicated" || mem != 8<<30 {
		t.Fatalf("biggestGPU = %q, %d", name, mem)
	}
	if name, mem := biggestGPU(gs[:1]); name != "" || mem != 0 {
		t.Fatalf("only a reserve should be unknown, got %q, %d", name, mem)
	}
	// Integrated GPUs with a large reserve are still not a limit.
	for _, n := range []string{"AMD Radeon(TM) Graphics", "AMD Radeon 780M", "Intel(R) UHD Graphics 770", "Intel(R) Iris(R) Xe Graphics", "Intel(R) Arc(TM) Graphics", "AMD Radeon(TM) Vega 8 Graphics"} {
		if name, mem := biggestGPU([]GPU{{Name: n, MemTotal: 4 << 30}}); mem != 0 {
			t.Errorf("%q counted as dedicated: %q, %d", n, name, mem)
		}
	}
	for _, n := range []string{"AMD Radeon RX 6800S", "NVIDIA GeForce RTX 4060 Laptop GPU", "Intel(R) Arc(TM) A770 Graphics"} {
		if _, mem := biggestGPU([]GPU{{Name: n, MemTotal: 8 << 30}}); mem != 8<<30 {
			t.Errorf("%q not counted as dedicated", n)
		}
	}
}

func TestModelMemoryRuns(t *testing.T) {
	name, mem := ModelMemory()
	t.Logf("model memory: %q, %d", name, mem)
}

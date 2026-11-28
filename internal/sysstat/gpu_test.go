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

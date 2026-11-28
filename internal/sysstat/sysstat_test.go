package sysstat

import (
	"os"
	"testing"
	"time"
)

// TestSampleThisProcess reads real stats on the machine running the test:
// macOS locally, Linux and Windows in CI.
func TestSampleThisProcess(t *testing.T) {
	var s Sampler
	first, err := s.Sample(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	// Burn some CPU so the second reading has something to measure.
	deadline := time.Now().Add(300 * time.Millisecond)
	for x := 0; time.Now().Before(deadline); x++ {
		_ = x * x
	}
	second, err := s.Sample(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	for _, smp := range []Sample{first, second} {
		if smp.MemTotal < 256<<20 || smp.MemUsed == 0 || smp.MemUsed > smp.MemTotal {
			t.Fatalf("memory %d / %d", smp.MemUsed, smp.MemTotal)
		}
		if smp.CPU < 0 || smp.CPU > 100 {
			t.Fatalf("system CPU %f", smp.CPU)
		}
		if !smp.ProcOK || smp.ProcRSS < 1<<20 {
			t.Fatalf("process stats %+v", smp)
		}
	}
	t.Logf("cpu %.1f%%, mem %.1f/%.1f GB, this process %.0f%% CPU, %.0f MB",
		second.CPU, float64(second.MemUsed)/(1<<30), float64(second.MemTotal)/(1<<30), second.ProcCPU, float64(second.ProcRSS)/(1<<20))
}

func TestMissingProcessIsNotAnError(t *testing.T) {
	var s Sampler
	smp, err := s.Sample(1 << 30)
	if err != nil || smp.ProcOK {
		t.Fatalf("sample %+v, err %v", smp, err)
	}
}

func TestDeltas(t *testing.T) {
	var s Sampler
	if v := s.cpuDelta(100, 1000); v != 0 {
		t.Fatalf("first reading = %f, want 0", v)
	}
	if v := s.cpuDelta(150, 1100); v != 50 {
		t.Fatalf("cpuDelta = %f, want 50", v)
	}
	if v := s.cpuDelta(10, 20); v != 0 {
		t.Fatalf("counter reset = %f, want 0", v)
	}

	s.procDelta(7, time.Second)
	s.prevWall = s.prevWall.Add(-time.Second) // pretend a second passed
	if v := s.procDelta(7, 2500*time.Millisecond); v < 140 || v > 160 {
		t.Fatalf("procDelta = %f, want about 150 (1.5 cores)", v)
	}
	if v := s.procDelta(8, 3*time.Second); v != 0 {
		t.Fatalf("new pid = %f, want 0", v)
	}
}

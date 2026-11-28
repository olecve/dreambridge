package main

import (
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/olecve/dreambridge/internal/sysstat"
)

type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestMonitorLogsReadings(t *testing.T) {
	var buf syncBuf
	b := testBridge(t)
	b.log = slog.New(slog.NewTextHandler(&buf, nil))
	b.startMonitor(50*time.Millisecond, 100*time.Millisecond)
	// Readings can be slow (on Windows, LibreHardwareMonitor is asked over
	// HTTP), so wait for two lines rather than a fixed time.
	deadline := time.Now().Add(10 * time.Second)
	for strings.Count(buf.String(), "msg=monitor") < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	b.Close()

	out := buf.String()
	if n := strings.Count(out, "msg=monitor"); n < 2 {
		t.Fatalf("%d monitor lines:\n%s", n, out)
	}
	if !strings.Contains(out, "cpu=") || !strings.Contains(out, "memory=") {
		t.Fatalf("readings missing:\n%s", out)
	}
}

func TestGPUSummary(t *testing.T) {
	g := sysstat.GPU{Name: "AMD Radeon RX 6800S", Busy: 97, MemUsed: 6 << 30, MemTotal: 8 << 30, TempC: 81, PowerW: 92}
	if got := gpuSummary(g); got != "AMD Radeon RX 6800S 97% 6.0/8.0GB 81C 92W" {
		t.Fatalf("summary %q", got)
	}
	if got := gpuSummary(sysstat.GPU{Name: "Apple M3", Busy: 5, TempC: -1, PowerW: -1}); got != "Apple M3 5%" {
		t.Fatalf("summary %q", got)
	}
}

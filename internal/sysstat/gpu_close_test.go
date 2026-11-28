package sysstat

import "testing"

// The sampler can be closed, used again and closed twice on every system;
// on Windows this frees and reopens the counter query.
func TestGPUSamplerClose(t *testing.T) {
	var s GPUSampler
	first := s.Read()
	s.Close()
	s.Close()
	if again := s.Read(); len(again) != len(first) {
		t.Errorf("%d adapters after reopening, %d before", len(again), len(first))
	}
	s.Close()
}

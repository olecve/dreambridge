package sysstat

import "testing"

// TestReadPower reads the real power source of the machine running the
// test; it must not crash and must give a sane percentage.
func TestReadPower(t *testing.T) {
	p := ReadPower()
	if p.Percent < -1 || p.Percent > 100 {
		t.Fatalf("power %+v", p)
	}
	t.Logf("power %+v", p)
}

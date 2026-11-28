package sysstat

import "testing"

func TestAdapterLoad(t *testing.T) {
	const d = "luid_0x00000000_0x0000D1B2"
	const i = "luid_0x00000000_0x0000E3F4"
	got := adapterLoad(map[string]float64{
		// Two copy engines at 60 % each: the adapter is 60 % busy, not 100.
		"pid_10_" + d + "_phys_0_eng_1_engtype_Copy": 60,
		"pid_10_" + d + "_phys_0_eng_2_engtype_Copy": 60,
		// One 3D engine used by two processes: their sum.
		"pid_10_" + d + "_phys_0_eng_0_engtype_3D": 30,
		"pid_11_" + d + "_phys_0_eng_0_engtype_3D": 25,
		"pid_12_" + i + "_phys_0_eng_0_engtype_3D": 3,
		"not a gpu engine":                         50,
	})
	if len(got) != 2 || got["0x00000000_0x0000d1b2"] != 60 || got["0x00000000_0x0000e3f4"] != 3 {
		t.Fatalf("load %v", got)
	}
	if l := adapterLoad(map[string]float64{"pid_1_" + d + "_phys_0_eng_0_engtype_3D": 70, "pid_2_" + d + "_phys_0_eng_0_engtype_3D": 50}); l["0x00000000_0x0000d1b2"] != 100 {
		t.Fatalf("over 100 %%: %v", l)
	}
}

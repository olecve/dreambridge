package sysstat

import "testing"

func TestParseIoreg(t *testing.T) {
	out := `+-o AGXAcceleratorG15G  <class AGXAcceleratorG15G>
    {
      "model" = "Apple M3"
      "PerformanceStatistics" = {"In use system memory"=1234567,"Device Utilization %"=37,"Renderer Utilization %"=30}
    }`
	gpus := parseIoreg(out)
	if len(gpus) != 1 || gpus[0].Name != "Apple M3" || gpus[0].Busy != 37 || gpus[0].MemUsed != 1234567 {
		t.Fatalf("gpus %+v", gpus)
	}
	if parseIoreg("nothing") != nil {
		t.Fatal("no statistics should give no GPUs")
	}
}

func TestParseDisplays(t *testing.T) {
	intel := `Graphics/Displays:

    Intel Iris Plus Graphics:

      Chipset Model: Intel Iris Plus Graphics
      Type: GPU
      Bus: Built-In
      VRAM (Dynamic, Max): 1536 MB
      Vendor: Intel
`
	dual := `Graphics/Displays:
    Intel UHD Graphics 630:
      Chipset Model: Intel UHD Graphics 630
      VRAM (Dynamic, Max): 1536 MB
    AMD Radeon Pro 5500M:
      Chipset Model: AMD Radeon Pro 5500M
      VRAM (Total): 4 GB
`
	apple := `Graphics/Displays:
    Apple M2:
      Chipset Model: Apple M2
      Type: GPU
      Total Number of Cores: 10
`
	cases := []struct {
		out  string
		name string
		want uint64
	}{
		{intel, "Intel Iris Plus Graphics", 1536 << 20},
		{dual, "AMD Radeon Pro 5500M", 4 << 30},
		{apple, "Apple M2", 16 << 30 / 3 * 2},
		{"nothing", "", 0},
	}
	for _, c := range cases {
		name, got := parseDisplays(c.out, 16<<30)
		if name != c.name || got != c.want {
			t.Errorf("parseDisplays = %q, %d; want %q, %d", name, got, c.name, c.want)
		}
	}
}

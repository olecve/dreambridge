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

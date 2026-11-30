package diag

import (
	"fmt"
	"strings"
	"testing"
)

func TestExplain(t *testing.T) {
	cases := []struct {
		err    string
		output []string
		want   string // part of the hint, "" for none
	}{
		{"sd-server error (HTTP 500): ", []string{"ggml_vulkan: Device memory allocation of size 2147483648 failed.", "ErrorOutOfDeviceMemory"}, "ran out of memory"},
		{"CUDA error: out of memory", nil, "ran out of memory"},
		{"download stalled: no data for 30s", nil, "kept dropping or stalling"},
		{"download interrupted (run it again to resume): read tcp: connection reset by peer", nil, "kept dropping or stalling"},
		{"sd-server request failed: read tcp: connection reset by peer", nil, ""}, // not a download: no Wi-Fi hint
		{"sd-server upscale failed: line 3, column 16: upscaler loading failed", []string{"[E] unsupported image upscaler weights: 'x2plus.pth' --- image_upscale.cpp:62"}, "cannot use this upscaler"},
		{"sd-server error (HTTP 500): line 59, column 14: unet segment 1/22 (unet.input_blocks.1) failed during weight preparation: execution engine cannot make enough memory available on MTL0: need 1610.44 MB device / 1098.44 MB budget, available 1521.99 MB device / unlimited budget", nil, "does not fit in the GPU's memory"},
		{"sd-server error (HTTP 400): cannot read model family from 'models/x.gguf'", nil, "could not load this model"},
		{"start sd-server: fork/exec ./sdcpp/sd-server: bad CPU type in executable", nil, "another CPU"},
		{"sd-server exited: exit status 0xc0000135", nil, "library sd-server needs is missing"},
		{"sd-server exited: exit status 1", []string{"ggml_vulkan: No devices found."}, "Vulkan could not use the GPU"},
		{"sd-server exited: signal: killed", nil, "killed"},
		{"download failed: HTTP 401: this file needs a login", nil, "needs an account"},
		{"something new", []string{"all good"}, ""},
		{"sd-server exited: exit status 1", []string{"ggml_vulkan: vk::Queue::submit: ErrorDeviceLost"}, "driver stopped responding"},
		{"sd-server error (HTTP 500): VK_ERROR_DEVICE_LOST", nil, "driver stopped responding"},
		{"sd-server exited: exit status 0xc00000fd", nil, ""}, // a stack overflow, not memory
		{"sd-server exited: exit status -1073741801", nil, "ran out of memory"},
		{"dreambridge did not shut down cleanly last time (started Nov 28 12:31, model m, safe mode off)", nil, "Safe mode"},
	}
	for _, c := range cases {
		got := Explain(c.err, c.output)
		if (c.want == "" && got != "") || !strings.Contains(got, c.want) {
			t.Errorf("Explain(%q, %q) = %q, want it to contain %q", c.err, c.output, got, c.want)
		}
	}
}

func TestExplainPrefersTheNewestOutputLine(t *testing.T) {
	got := Explain("exit status 1", []string{"failed to open some.cache", "ErrorOutOfDeviceMemory"})
	if !strings.Contains(got, "ran out of memory") {
		t.Fatalf("hint = %q", got)
	}
}

func TestRecorderKeepsTheNewest(t *testing.T) {
	var r Recorder
	for i := 0; i < MaxFailures+5; i++ {
		r.Add(Failure{Kind: KindGenerate, Error: fmt.Sprint(i)})
	}
	list := r.List()
	if len(list) != MaxFailures || list[0].Error != "5" || list[len(list)-1].Error != fmt.Sprint(MaxFailures+4) {
		t.Fatalf("kept %d, first %s, last %s", len(list), list[0].Error, list[len(list)-1].Error)
	}
	f := r.Add(Failure{Kind: KindCrash, Error: "sd-server exited: signal: killed"})
	if f.Time.IsZero() || f.Hint == "" {
		t.Fatalf("time and hint not filled: %+v", f)
	}
}

func TestTail(t *testing.T) {
	tail := NewTail(3)
	fmt.Fprint(tail, "one\ntwo\r\n\nthree\nfour\nfi")
	if got := strings.Join(tail.Lines(), "|"); got != "two|three|four|fi" {
		t.Fatalf("lines = %q", got)
	}
	tail.Reset()
	if len(tail.Lines()) != 0 {
		t.Fatal("reset kept lines")
	}
}

func TestExplainPermissionDenied(t *testing.T) {
	if got := Explain("image copy of r7 not saved: open outputs/images/x.png: permission denied", nil); !strings.Contains(got, "may not write there") {
		t.Fatalf("hint = %q", got)
	}
}

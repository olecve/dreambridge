package main

import (
	"strings"
	"testing"

	"github.com/olecve/dreambridge/internal/tui"
)

func TestLoRAWatcherReadsSDServersReports(t *testing.T) {
	var w loraWatcher
	out := strings.Join([]string{
		"[I] loading tensors completed --- model_loader.cpp:1458",
		`[I] (722 / 722) LoRA tensors have been applied, lora_file_path = /m/loras/pixel-art-xl.safetensors --- lora.hpp:1135`,
		"[W] Only (0 / 192) LoRA tensors have been applied, lora_file_path = /m/loras/sd15-style.safetensors --- lora.hpp:1132",
		"[W] (192 / 192) incompatible LoRA tensors have been skipped, lora_file_path = /m/loras/sd15-style.safetensors --- lora.hpp:1139",
		// Per component, each line counts all of the file's 120 tensors.
		"[I] diffusion: (100 / 120) LoRA tensors have been applied, lora_file_path = /m/loras/split.safetensors --- lora.hpp:1135",
		"[I] te: (20 / 120) LoRA tensors have been applied, lora_file_path = /m/loras/split.safetensors --- lora.hpp:1135",
	}, "\n") + "\n"
	// In two pieces, split mid-line, as a pipe delivers it.
	w.Write([]byte(out[:57]))
	w.Write([]byte(out[57:]))
	got := w.Results("/m/loras")
	if r := got["pixel-art-xl.safetensors"]; r.Applied != 722 || r.Total != 722 || r.Skipped != 0 {
		t.Errorf("pixel-art-xl (a Windows path): %+v", r)
	}
	if r := got["sd15-style.safetensors"]; r.Applied != 0 || r.Skipped != 192 || r.Total != 192 {
		t.Errorf("sd15-style: %+v", r)
	}
	if r := got["split.safetensors"]; r.Applied != 120 || r.Total != 120 {
		t.Errorf("per component: %+v, want 120 of 120, not of 240", r)
	}
	w.reset()
	if len(w.Results("/m/loras")) != 0 {
		t.Fatal("a new sd-server starts with no results")
	}
}

func TestLoRAResultsAreKeptPerSubfolder(t *testing.T) {
	var w loraWatcher
	w.Write([]byte(`[I] (10 / 10) LoRA tensors have been applied, lora_file_path = C:\Models\loras\portraits\style.safetensors --- lora.hpp:1135` + "\n" +
		`[W] Only (0 / 10) LoRA tensors have been applied, lora_file_path = C:\Models\loras\landscapes\style.safetensors --- lora.hpp:1132` + "\n"))
	got := w.Results(`C:\models\loras`) // Windows paths, any case
	if got["portraits/style.safetensors"].Applied != 10 || got["landscapes/style.safetensors"].Total != 10 || got["landscapes/style.safetensors"].Applied != 0 {
		t.Fatalf("results %+v", got)
	}
}

func TestANewApplicationForgetsEarlierSkips(t *testing.T) {
	var w loraWatcher
	w.Write([]byte("[W] Only (22 / 722) LoRA tensors have been applied, lora_file_path = /m/loras/x.safetensors\n" +
		"[W] (700 / 722) incompatible LoRA tensors have been skipped, lora_file_path = /m/loras/x.safetensors\n"))
	if r := w.Results("/m/loras")["x.safetensors"]; r.Skipped != 700 {
		t.Fatalf("first: %+v", r)
	}
	// The file was replaced; the next generation applies all of it.
	w.Write([]byte("[I] (722 / 722) LoRA tensors have been applied, lora_file_path = /m/loras/x.safetensors\n"))
	if r := w.Results("/m/loras")["x.safetensors"]; r.Applied != 722 || r.Skipped != 0 {
		t.Fatalf("after a clean application: %+v", r)
	}
}

func TestLoRAResultsEndWithTheirEngine(t *testing.T) {
	b := testBridge(t)
	b.loraLog.Write([]byte("[I] (10 / 10) LoRA tensors have been applied, lora_file_path = /m/loras/x.safetensors\n"))
	if len(b.loraLog.Results("/m/loras")) != 1 {
		t.Fatal("setup")
	}
	if err := b.Use(tui.Choice{Fake: true}); err != nil {
		t.Fatal(err)
	}
	if got := b.Status().LoRAResults; len(got) != 0 {
		t.Fatalf("the fake engine shows the old sd-server's LoRA results: %+v", got)
	}
}

//go:build !windows

package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/olecve/dreambridge/internal/diag"
	"github.com/olecve/dreambridge/internal/modelinfo"
	"github.com/olecve/dreambridge/internal/tui"
)

// TestStatusDoesNotWaitForAStoppingProcess switches away from an sd-server
// that ignores the stop signal, and checks the dashboard's Status call is
// answered at once meanwhile.
func TestStatusDoesNotWaitForAStoppingProcess(t *testing.T) {
	stubborn := filepath.Join(t.TempDir(), "sd-server")
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("needs perl for a process that ignores SIGTERM")
	}
	// The stub creates a marker once it ignores SIGTERM. Starting a new
	// executable can take a while (macOS scans new files), so the test waits
	// for the marker instead of guessing a delay.
	marker := filepath.Join(filepath.Dir(stubborn), "running")
	os.WriteFile(stubborn, []byte("#!"+perl+"\n$SIG{TERM} = 'IGNORE'; open(my $f, '>', '"+marker+"'); close($f); sleep 1 while 1;\n"), 0o755)
	old := stopGrace
	stopGrace = 2 * time.Second
	defer func() { stopGrace = old }()

	b := testBridge(t)
	b.base.sdServerBin = stubborn
	b.base.sdURL = "http://127.0.0.1:" + strconv.Itoa(freePort(t))
	if err := b.Use(tui.Choice{ModelPath: "/models/m.gguf"}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the stub sd-server did not start")
		}
	}

	done := make(chan error, 1)
	go func() { done <- b.Use(tui.Choice{Fake: true}) }()
	time.Sleep(300 * time.Millisecond) // Use is now waiting for the process

	start := time.Now()
	st := b.Status()
	if took := time.Since(start); took > 200*time.Millisecond {
		t.Fatalf("Status took %s while a process was stopping", took)
	}
	_ = st
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took < time.Second {
		t.Fatalf("the switch took only %s: the process did not ignore SIGTERM, so the test proved nothing", took)
	}
	if b.Status().Engine != "fake" {
		t.Fatalf("engine after the switch: %s", b.Status().Engine)
	}
}

// TestChildThatExitsAtOnceIsNotShownReady starts an "sd-server" that exits
// immediately, and checks the crash stays visible.
func TestChildThatExitsAtOnceIsNotShownReady(t *testing.T) {
	quitter := filepath.Join(t.TempDir(), "sd-server")
	os.WriteFile(quitter, []byte("#!/bin/sh\necho 'fatal: cannot load model' >&2\nexit 3\n"), 0o755)
	b := testBridge(t)
	b.base.sdServerBin = quitter
	b.base.sdURL = "http://127.0.0.1:" + strconv.Itoa(freePort(t))
	if err := b.Use(tui.Choice{ModelPath: "/models/broken.gguf"}); err != nil {
		t.Fatal(err)
	}
	var fails []diagFailure
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if fails = failuresOf(b); len(fails) > 0 {
			break
		}
	}
	if len(fails) != 1 || fails[0].kind != "crash" || fails[0].model != "broken.gguf" {
		t.Fatalf("failures %+v", fails)
	}
	time.Sleep(100 * time.Millisecond)
	if err := b.Health(context.Background()); err == nil || !strings.Contains(err.Error(), "exited") {
		t.Fatalf("health after the crash: %v", err)
	}
}

type diagFailure struct{ kind, model string }

func failuresOf(b *bridge) []diagFailure {
	var out []diagFailure
	for _, f := range b.Failures() {
		out = append(out, diagFailure{string(f.Kind), f.Model})
	}
	return out
}

// TestModeArguments checks the arguments sd-server gets in each GPU mode,
// before the user's own so those can override them.
func TestModeArguments(t *testing.T) {
	for mode, want := range map[tui.GPUMode]string{
		tui.ModeSafe: "--vae-tiling --backend vae=cpu",
		tui.ModeCPU:  "--backend cpu --vae-tiling",
	} {
		dir := t.TempDir()
		argsFile := filepath.Join(dir, "args")
		stub := filepath.Join(dir, "sd-server")
		os.WriteFile(stub, []byte("#!/bin/sh\necho \"$@\" > '"+argsFile+"'\nexec sleep 30\n"), 0o755)

		b := testBridge(t)
		b.base.sdServerBin = stub
		b.base.sdURL = "http://127.0.0.1:" + strconv.Itoa(freePort(t))
		b.base.sdArgs = []string{"--vae-tile-size", "128x128"}
		b.SetMode(mode)
		if err := b.Use(tui.Choice{ModelPath: "/models/m.gguf"}); err != nil {
			t.Fatal(err)
		}
		var args string
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if data, err := os.ReadFile(argsFile); err == nil && len(data) > 0 {
				args = strings.TrimSpace(string(data))
				break
			}
		}
		at, user := strings.Index(args, want), strings.Index(args, "--vae-tile-size 128x128")
		if at < 0 || user < at {
			t.Fatalf("%s: args %q, want %q before the user's", mode, args, want)
		}
		if st := b.Status(); st.Mode != mode {
			t.Fatalf("%s: status %+v", mode, st)
		}
		b.Close()
	}
}

// TestIntegratedGPUFromListDevices uses a stub sd-server that prints the
// device lines of a laptop with a built-in and a dedicated GPU.
func TestIntegratedGPUFromListDevices(t *testing.T) {
	stub := filepath.Join(t.TempDir(), "sd-server")
	os.WriteFile(stub, []byte(`#!/bin/sh
echo 'ggml_vulkan: 0 = AMD Radeon RX 7600 (AMD proprietary driver) | uma: 0 | rebar: 1'
echo 'ggml_vulkan: 1 = AMD Radeon(TM) Graphics (AMD proprietary driver) | uma: 1 | rebar: 1'
`), 0o755)
	dev, err := integratedGPU(stub)
	if err != nil || dev.Backend != "vulkan1" || dev.Name != "AMD Radeon(TM) Graphics" {
		t.Fatalf("device %+v, %v", dev, err)
	}

	none := filepath.Join(t.TempDir(), "sd-server")
	os.WriteFile(none, []byte("#!/bin/sh\necho 'MTL0\tApple M3'\n"), 0o755)
	if _, err := integratedGPU(none); !errors.Is(err, errNoIntegratedGPU) {
		t.Fatalf("no integrated GPU: %v", err)
	}
}

// TestClientSwitchesModels lists the models folder on the control port and
// switches models with /select, like Local Dream's controller does.
func TestClientSwitchesModels(t *testing.T) {
	dir := t.TempDir()
	models := filepath.Join(dir, "models")
	os.Mkdir(models, 0o755)
	// __upscaler__ is the id Local Dream reserves for upscaling: not listed.
	for _, f := range []string{"a.gguf", "b.safetensors", "__upscaler__.gguf"} {
		os.WriteFile(filepath.Join(models, f), []byte("x"), 0o644)
	}
	argsFile := filepath.Join(dir, "args")
	stub := filepath.Join(dir, "sd-server")
	os.WriteFile(stub, []byte("#!/bin/sh\necho \"$@\" >> '"+argsFile+"'\nexec sleep 30\n"), 0o755)

	b := testBridge(t)
	b.base.sdServerBin = stub
	b.base.sdURL = "http://127.0.0.1:" + strconv.Itoa(freePort(t))
	b.dirs = func() []string { return []string{models} }
	if err := b.Use(tui.Choice{ModelPath: filepath.Join(models, "a.gguf")}); err != nil {
		t.Fatal(err)
	}
	ctl := "http://127.0.0.1:" + strconv.Itoa(b.base.controlPort)

	resp, err := http.Get(ctl + "/models")
	if err != nil {
		t.Fatal(err)
	}
	var cat struct {
		Models []struct{ ID string } `json:"models"`
	}
	json.NewDecoder(resp.Body).Decode(&cat)
	resp.Body.Close()
	if len(cat.Models) != 2 || cat.Models[0].ID != "a" || cat.Models[1].ID != "b" {
		t.Fatalf("catalog %+v", cat.Models)
	}

	resp, err = http.Post(ctl+"/select", "application/json", strings.NewReader(`{"model_id":"b","width":512,"height":512}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("select: %d", resp.StatusCode)
	}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		data, _ := os.ReadFile(argsFile)
		if strings.Contains(string(data), "b.safetensors") && b.Status().Model == "b.safetensors" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("sd-server was not started with b: %q, status %+v", data, b.Status())
		}
	}
	resp, err = http.Get(ctl + "/status")
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if st["serving_model_id"] != "b" || st["state"] != "starting" { // the stub never answers health checks
		t.Fatalf("status %+v", st)
	}
}

// TestCrashAfterAClientSwitchKeepsRunning: in plain mode a crash of the
// startup model ends dreambridge, but a crash of a model a client switched
// to is only reported, so the client can read it and pick another model.
func TestCrashAfterAClientSwitchKeepsRunning(t *testing.T) {
	dir := t.TempDir()
	models := filepath.Join(dir, "models")
	os.Mkdir(models, 0o755)
	os.WriteFile(filepath.Join(models, "crashes.gguf"), []byte("x"), 0o644)
	stub := filepath.Join(dir, "sd-server")
	os.WriteFile(stub, []byte("#!/bin/sh\nexit 1\n"), 0o755)

	b := testBridge(t)
	b.base.sdServerBin = stub
	b.base.sdURL = "http://127.0.0.1:" + strconv.Itoa(freePort(t))
	b.dirs = func() []string { return []string{models} }
	if err := b.switchTo("crashes"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); len(b.Failures()) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the crash was not recorded")
		}
	}
	select {
	case err := <-b.childErr:
		t.Fatalf("a client's model crashing would end plain mode: %v", err)
	default:
	}
}

func TestNoGPUProbeAfterClose(t *testing.T) {
	dir := t.TempDir()
	ran := filepath.Join(dir, "ran")
	stub := filepath.Join(dir, "sd-server-probe")
	os.WriteFile(stub, []byte("#!/bin/sh\ntouch '"+ran+"'\n"), 0o755)
	b := testBridge(t)
	b.base.sdServerBin = stub
	b.SetMode(tui.ModeIGPU)
	b.Close()
	if err := b.Use(tui.Choice{ModelPath: "/models/m.gguf"}); !errors.Is(err, errShuttingDown) {
		t.Fatalf("Use after Close: %v", err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("sd-server --list-devices ran after Close")
	}
}

func TestImageCopiesAreOwnerOnly(t *testing.T) {
	b := testBridge(t)
	b.keepImage("r1", image.NewRGBA(image.Rect(0, 0, 8, 8)), nil, 42)
	files, _ := filepath.Glob(filepath.Join(b.outputsDir, "images", "*", "*.png"))
	if len(files) != 1 {
		t.Fatalf("files %v", files)
	}
	for _, p := range []string{files[0], filepath.Dir(files[0]), filepath.Join(b.outputsDir, "images")} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s is %v, want owner only", p, fi.Mode().Perm())
		}
	}
}

func TestFailedImageCopyIsRecorded(t *testing.T) {
	b := testBridge(t)
	os.WriteFile(filepath.Join(b.outputsDir, "images"), []byte("a file, not a folder"), 0o644)
	b.keepImage("r7", image.NewRGBA(image.Rect(0, 0, 8, 8)), nil, 1)
	f := b.Failures()
	if len(f) != 1 || f[0].Kind != diag.KindSave || !strings.Contains(f[0].Error, "r7") || len(f[0].Output) != 0 {
		t.Fatalf("failures %+v", f)
	}
}

// TestUpscalersAreOfferedWithTheirFolder starts sd-server over the models
// folder that holds the upscalers, and lists them in the control catalog.
func TestUpscalersAreOfferedWithTheirFolder(t *testing.T) {
	dir := t.TempDir()
	models := filepath.Join(dir, "models")
	os.MkdirAll(filepath.Join(models, "upscalers"), 0o755)
	os.WriteFile(filepath.Join(models, "m.gguf"), []byte("x"), 0o644)
	up := filepath.Join(models, "upscalers", "RealESRGAN_x4plus.pth")
	os.WriteFile(up, []byte("x"), 0o644)
	argsFile := filepath.Join(dir, "args")
	stub := filepath.Join(dir, "sd-server")
	os.WriteFile(stub, []byte("#!/bin/sh\necho \"$@\" > '"+argsFile+"'\nexec sleep 30\n"), 0o755)

	b := testBridge(t)
	b.base.sdServerBin = stub
	b.base.sdURL = "http://127.0.0.1:" + strconv.Itoa(freePort(t))
	b.dirs = func() []string { return []string{models} }
	if err := b.Use(tui.Choice{ModelPath: filepath.Join(models, "m.gguf")}); err != nil {
		t.Fatal(err)
	}
	var args string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline) && args == ""; time.Sleep(50 * time.Millisecond) {
		data, _ := os.ReadFile(argsFile)
		args = strings.TrimSpace(string(data))
	}
	if !strings.Contains(args, "--model-dir "+models) || !strings.Contains(args, "--completed-ttl-seconds 60") {
		t.Fatalf("args %q, want --model-dir %s and a short job retention", args, models)
	}
	if !b.sw.CanUpscale() {
		t.Fatal("upscaling should be on")
	}
	resp, err := http.Get("http://127.0.0.1:" + strconv.Itoa(b.base.controlPort) + "/models")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var cat struct {
		Upscalers []struct{ ID, Path string } `json:"upscalers"`
		Models    []struct{ ID string }       `json:"models"`
	}
	json.NewDecoder(resp.Body).Decode(&cat)
	if len(cat.Upscalers) != 1 || cat.Upscalers[0].ID != "RealESRGAN_x4plus" || cat.Upscalers[0].Path != upscalerToken(up) {
		t.Fatalf("upscalers %+v", cat.Upscalers)
	}
	for _, m := range cat.Models {
		if m.ID == "RealESRGAN_x4plus" {
			t.Fatal("an upscaler is listed as a model")
		}
	}
}

// TestChosenLoRAsReachSDServer starts sd-server with the LoRA folder and
// applies only the chosen LoRAs that are still there.
func TestChosenLoRAsReachSDServer(t *testing.T) {
	dir := t.TempDir()
	models := filepath.Join(dir, "models")
	os.MkdirAll(filepath.Join(models, "loras"), 0o755)
	os.WriteFile(filepath.Join(models, "m.gguf"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(models, "loras", "pixel.safetensors"), []byte("x"), 0o644)
	argsFile := filepath.Join(dir, "args")
	stub := filepath.Join(dir, "sd-server")
	os.WriteFile(stub, []byte("#!/bin/sh\necho \"$@\" > '"+argsFile+"'\nexec sleep 30\n"), 0o755)

	b := testBridge(t)
	b.base.sdServerBin = stub
	b.base.sdURL = "http://127.0.0.1:" + strconv.Itoa(freePort(t))
	b.dirs = func() []string { return []string{models} }
	b.SetLoRAs([]tui.LoRA{{Rel: "pixel.safetensors", Weight: 0.8}, {Rel: "gone.safetensors", Weight: 1}})
	if err := b.Use(tui.Choice{ModelPath: filepath.Join(models, "m.gguf")}); err != nil {
		t.Fatal(err)
	}
	var args string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline) && args == ""; time.Sleep(50 * time.Millisecond) {
		data, _ := os.ReadFile(argsFile)
		args = strings.TrimSpace(string(data))
	}
	if !strings.Contains(args, "--lora-model-dir "+filepath.Join(models, "loras")) {
		t.Fatalf("args %q", args)
	}
	got := b.activeLoRAs(filepath.Join(models, "loras"), "")
	if len(got) != 1 || got[0].Path != "pixel.safetensors" || got[0].Multiplier != 0.8 {
		t.Fatalf("active loras %+v: a LoRA no longer in the folder must be left out", got)
	}
}

// TestLoRAFolderExistsBeforeTheFirstLoRA: a model started before any LoRA
// is downloaded still gets the folder the picker downloads into.
func TestLoRAFolderExistsBeforeTheFirstLoRA(t *testing.T) {
	dir := t.TempDir()
	models := filepath.Join(dir, "models")
	os.MkdirAll(models, 0o755)
	os.WriteFile(filepath.Join(models, "m.gguf"), []byte("x"), 0o644)
	argsFile := filepath.Join(dir, "args")
	stub := filepath.Join(dir, "sd-server")
	os.WriteFile(stub, []byte("#!/bin/sh\necho \"$@\" > '"+argsFile+"'\nexec sleep 30\n"), 0o755)

	b := testBridge(t)
	b.base.sdServerBin = stub
	b.base.sdURL = "http://127.0.0.1:" + strconv.Itoa(freePort(t))
	b.dirs = func() []string { return []string{models} }
	if err := b.Use(tui.Choice{ModelPath: filepath.Join(models, "m.gguf")}); err != nil {
		t.Fatal(err)
	}
	var args string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline) && args == ""; time.Sleep(50 * time.Millisecond) {
		data, _ := os.ReadFile(argsFile)
		args = strings.TrimSpace(string(data))
	}
	loras := filepath.Join(models, "loras")
	if !strings.Contains(args, "--lora-model-dir "+loras) {
		t.Fatalf("args %q", args)
	}
	// The first LoRA arrives while the model runs: it applies at once.
	os.WriteFile(filepath.Join(loras, "pixel.safetensors"), []byte("x"), 0o644)
	b.SetLoRAs([]tui.LoRA{{Rel: "pixel.safetensors", Weight: 0.8}})
	if got := b.activeLoRAs(loras, ""); len(got) != 1 {
		t.Fatalf("active %+v", got)
	}
}

func TestUsersLoRAFolderWins(t *testing.T) {
	dir := t.TempDir()
	models := filepath.Join(dir, "models")
	own := filepath.Join(dir, "my-loras")
	os.MkdirAll(filepath.Join(models, "loras"), 0o755)
	os.MkdirAll(own, 0o755)
	os.WriteFile(filepath.Join(models, "m.gguf"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(own, "mine.safetensors"), []byte("x"), 0o644)
	argsFile := filepath.Join(dir, "args")
	stub := filepath.Join(dir, "sd-server")
	os.WriteFile(stub, []byte("#!/bin/sh\necho \"$@\" > '"+argsFile+"'\nexec sleep 30\n"), 0o755)

	b := testBridge(t)
	b.base.sdServerBin = stub
	b.base.sdURL = "http://127.0.0.1:" + strconv.Itoa(freePort(t))
	b.base.sdArgs = []string{"--lora-model-dir", own}
	b.dirs = func() []string { return []string{models} }
	if err := b.Use(tui.Choice{ModelPath: filepath.Join(models, "m.gguf")}); err != nil {
		t.Fatal(err)
	}
	var args string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline) && args == ""; time.Sleep(50 * time.Millisecond) {
		data, _ := os.ReadFile(argsFile)
		args = strings.TrimSpace(string(data))
	}
	if strings.Count(args, "--lora-model-dir") != 1 || !strings.Contains(args, "--lora-model-dir "+own) {
		t.Fatalf("args %q: only the user's LoRA folder", args)
	}
	if st := b.Status(); st.LoRADir != own {
		t.Fatalf("status LoRADir %q", st.LoRADir)
	}
	b.SetLoRAs([]tui.LoRA{{Rel: "mine.safetensors", Weight: 1}})
	if got := b.activeLoRAs(own, ""); len(got) != 1 {
		t.Fatalf("active %+v", got)
	}
}

func TestStatusNamesTheModelFamily(t *testing.T) {
	dir := t.TempDir()
	models := filepath.Join(dir, "models")
	os.MkdirAll(models, 0o755)
	model := filepath.Join(models, "photo.safetensors")
	writeSafetensorsHeader(t, model, map[string][]int64{
		"model.diffusion_model.input_blocks.4.1.transformer_blocks.0.attn2.to_k.weight": {640, 2048},
	})
	stub := filepath.Join(dir, "sd-server")
	os.WriteFile(stub, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755)
	b := testBridge(t)
	b.base.sdServerBin = stub
	b.base.sdURL = "http://127.0.0.1:" + strconv.Itoa(freePort(t))
	b.dirs = func() []string { return []string{models} }
	if err := b.Use(tui.Choice{ModelPath: model}); err != nil {
		t.Fatal(err)
	}
	if st := b.Status(); st.ModelFamily != "SDXL" {
		t.Fatalf("model family %q", st.ModelFamily)
	}
}

func writeSafetensorsHeader(t *testing.T, path string, tensors map[string][]int64) {
	t.Helper()
	h := map[string]any{}
	for k, shape := range tensors {
		h[k] = map[string]any{"dtype": "F16", "shape": shape, "data_offsets": []int{0, 0}}
	}
	raw, _ := json.Marshal(h)
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint64(buf, uint64(len(raw)))
	if err := os.WriteFile(path, append(buf, raw...), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReportNamesLoRAFamilies(t *testing.T) {
	dir := t.TempDir()
	writeSafetensorsHeader(t, filepath.Join(dir, "sd15.safetensors"), map[string][]int64{
		"lora_unet_down_blocks_0_attentions_0_transformer_blocks_0_attn2_to_k.lora_down.weight": {8, 768},
	})
	c := baseConfig()
	c.loraDir, c.family = dir, "SDXL"
	got := reportLoRAs([]tui.LoRA{{Rel: "sd15.safetensors", Weight: 0.8}, {Rel: "gone.safetensors", Weight: 1}}, c,
		map[string]tui.LoRAResult{"sd15.safetensors": {Applied: 0, Skipped: 192, Total: 192}})
	if !strings.Contains(got, "sd-server applied 0 of 192 parts, skipped 192") {
		t.Fatalf("report: %s", got)
	}
	if !strings.Contains(got, "sd15.safetensors 0.8 (for SD 1.5, does not fit the SDXL model)") || !strings.Contains(got, "gone.safetensors 1 (for unknown family)") {
		t.Fatalf("report: %s", got)
	}
}

func TestLoRAsForAnotherFamilyAreNotSent(t *testing.T) {
	dir := t.TempDir()
	writeSafetensorsHeader(t, filepath.Join(dir, "sd15.safetensors"), map[string][]int64{
		"lora_unet_down_blocks_0_attentions_0_transformer_blocks_0_attn2_to_k.lora_down.weight": {8, 768},
	})
	writeSafetensorsHeader(t, filepath.Join(dir, "xl.safetensors"), map[string][]int64{
		"lora_unet_input_blocks_4_1_transformer_blocks_0_attn2_to_k.lora_down.weight": {16, 2048},
	})
	os.WriteFile(filepath.Join(dir, "mystery.safetensors"), []byte("not a header"), 0o644)
	b := testBridge(t)
	b.SetLoRAs([]tui.LoRA{{Rel: "sd15.safetensors", Weight: 0.8}, {Rel: "xl.safetensors", Weight: 0.7}, {Rel: "mystery.safetensors", Weight: 1}})
	got := b.activeLoRAs(dir, modelinfo.SDXL)
	var names []string
	for _, l := range got {
		names = append(names, l.Path)
	}
	if strings.Join(names, ",") != "xl.safetensors,mystery.safetensors" {
		t.Fatalf("sent %v: the SD 1.5 LoRA must be left out on an SDXL model, the unknown one kept", names)
	}
	if got := b.activeLoRAs(dir, modelinfo.SD15); len(got) != 2 || got[0].Path != "sd15.safetensors" {
		t.Fatalf("on SD 1.5: %+v", got)
	}
}

func TestNameGuessesDoNotDropLoRAs(t *testing.T) {
	dir := t.TempDir()
	writeSafetensorsHeader(t, filepath.Join(dir, "sd15.safetensors"), map[string][]int64{
		"lora_unet_down_blocks_0_attentions_0_transformer_blocks_0_attn2_to_k.lora_down.weight": {8, 768},
	})
	b := testBridge(t)
	b.SetLoRAs([]tui.LoRA{{Rel: "sd15.safetensors", Weight: 0.8}})
	// "portraitXL.ckpt" looks like SDXL by name but has no header: its sure
	// family is unknown, so the LoRA is still sent.
	model := tui.ModelFamilySure(filepath.Join(t.TempDir(), "portraitXL.ckpt"))
	if got := b.activeLoRAs(dir, model); len(got) != 1 {
		t.Fatalf("a name guess dropped the LoRA: %+v", got)
	}
}

func TestTheLastModelIsSaved(t *testing.T) {
	dir := t.TempDir()
	stub := filepath.Join(dir, "sd-server")
	os.WriteFile(stub, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755)
	b := testBridge(t)
	path := filepath.Join(dir, "settings.json")
	b.restore(path, settings{})
	if err := b.Use(tui.Choice{Fake: true}); err != nil {
		t.Fatal(err)
	}
	if s, _ := loadSettings(path); s.LastModel != "" {
		t.Fatalf("the fake engine is not a model to remember: %q", s.LastModel)
	}
	b.base.sdServerBin = stub
	b.base.sdURL = "http://127.0.0.1:" + strconv.Itoa(freePort(t))
	model := filepath.Join(dir, "m.gguf")
	if err := b.Use(tui.Choice{ModelPath: model}); err != nil {
		t.Fatal(err)
	}
	if s, _ := loadSettings(path); s.LastModel != model {
		t.Fatalf("saved last model %q, want %q", s.LastModel, model)
	}
}

func TestEachGenerationLogsTheLoRAsSent(t *testing.T) {
	var logs strings.Builder
	b := testBridge(t)
	b.log = slog.New(slog.NewTextHandler(&logs, nil))
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "style.safetensors"), []byte("x"), 0o644)
	send := b.loraSender(dir, "")
	if got := send("r6"); len(got) != 0 || strings.Contains(logs.String(), "loras sent") {
		t.Fatalf("no LoRAs chosen: sent %v, log:\n%s", got, logs.String())
	}
	b.SetLoRAs([]tui.LoRA{{Rel: "style.safetensors", Weight: 0.8}})
	if got := describeSent(send("r7")); got != "style.safetensors:0.8" {
		t.Fatalf("sent %q", got)
	}
	if !strings.Contains(logs.String(), `msg="loras sent" id=r7 loras=style.safetensors:0.8`) {
		t.Fatalf("log:\n%s", logs.String())
	}
}

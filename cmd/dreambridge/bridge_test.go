package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/olecve/dreambridge/internal/diag"
	"github.com/olecve/dreambridge/internal/engine"
	"github.com/olecve/dreambridge/internal/server"
	"github.com/olecve/dreambridge/internal/tui"
)

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func testBridge(t *testing.T) *bridge {
	c := baseConfig()
	c.host, c.localOnly = "127.0.0.1", true
	c.port, c.controlPort = freePort(t), freePort(t)
	c.fakeStepDelay = time.Millisecond
	c.scheduler = "dpm"
	b := newBridge(c, slog.New(slog.NewTextHandler(io.Discard, nil)), io.Discard, "", nil)
	b.outputsDir = t.TempDir()
	models := t.TempDir() // never the user's models folder: model starts create loras/ there
	b.dirs = func() []string { return []string{models} }
	if err := b.Listen(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	return b
}

func TestBridgeFakeEngineSelfTest(t *testing.T) {
	b := testBridge(t)
	if err := b.Health(context.Background()); err == nil {
		t.Fatal("health should fail before a model is chosen")
	}
	if err := b.Use(tui.Choice{Fake: true}); err != nil {
		t.Fatal(err)
	}
	if err := b.WaitReady(context.Background(), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	res, err := b.SelfTest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Width != 512 || res.Warning != "" {
		t.Fatalf("result %+v", res)
	}
	if _, err := os.Stat(res.Path); err != nil {
		t.Fatalf("test image not saved: %v", err)
	}
	if st := b.Status(); st.Engine != "fake" || st.GenPort != b.base.port || st.Addrs != nil {
		t.Fatalf("status %+v", st)
	}
	resp, err := http.Get("http://127.0.0.1:" + strconv.Itoa(b.base.controlPort) + "/models")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("control port: %v", err)
	}
	resp.Body.Close()
}

func TestBridgeMissingSDServer(t *testing.T) {
	b := testBridge(t)
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	os.Chdir(t.TempDir())
	if err := b.Use(tui.Choice{ModelPath: "/models/m.gguf"}); !errors.Is(err, errSDServerNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestWithModelResetsDefaultsBetweenModels(t *testing.T) {
	c := baseConfig()
	sdxs := withModel(c, tui.Choice{ModelPath: "/m/sdxs-512.gguf"})
	if sdxs.steps != 1 || sdxs.cfg != 1 || sdxs.modelID != "sdxs-512" || sdxs.engine != "sdserver" {
		t.Fatalf("sdxs %+v", sdxs)
	}
	xl := withModel(sdxs, tui.Choice{ModelPath: "/m/sd_xl_base_1.0.safetensors"})
	if xl.steps != defaultSteps || xl.cfg != defaultCFG || !xl.isSDXL || xl.modelSize != 1024 {
		t.Fatalf("switching from sdxs to sdxl kept old settings: %+v", xl)
	}
	fake := withModel(xl, tui.Choice{Fake: true})
	if fake.engine != "fake" || fake.model != "" || fake.isSDXL || fake.modelSize != defaultSize || fake.modelID != "fake" {
		t.Fatalf("fake %+v", fake)
	}
	ext := withModel(c, tui.Choice{External: true})
	if ext.engine != "sdserver" || ext.model != "" {
		t.Fatalf("external %+v", ext)
	}
}

func TestFreeSDURL(t *testing.T) {
	port := freePort(t)
	free := "http://127.0.0.1:" + strconv.Itoa(port)
	got, busy, err := freeSDURL(free)
	if err != nil || busy || got != free {
		t.Fatalf("free port: %q %v %v", got, busy, err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got, busy, err = freeSDURL(free)
	if err != nil || !busy || got == free || !strings.HasPrefix(got, "http://127.0.0.1:") {
		t.Fatalf("busy port: %q %v %v", got, busy, err)
	}

	if _, _, err := freeSDURL("http://127.0.0.1"); err == nil {
		t.Fatal("a URL without a port should fail")
	}
}

func TestBridgeRecordsStartFailureWithHint(t *testing.T) {
	b := testBridge(t)
	b.base.sdServerBin = filepath.Join(t.TempDir(), "no-such-sd-server")
	b.base.sdURL = "http://127.0.0.1:" + strconv.Itoa(freePort(t))
	if err := b.Use(tui.Choice{ModelPath: "/models/m.gguf"}); err == nil {
		t.Fatal("expected a start error")
	}
	fails := b.Failures()
	if len(fails) != 1 || fails[0].Kind != "start" || fails[0].Model != "m.gguf" || fails[0].Hint == "" {
		t.Fatalf("failures %+v", fails)
	}
}

func TestBridgeRecordsGenerateFailuresButNotHangups(t *testing.T) {
	b := testBridge(t)
	b.Use(tui.Choice{Fake: true})
	ev := b.gen.Events
	ev.GenerateDone(server.Timing{}, errors.New("sd-server error (HTTP 500): ErrorOutOfDeviceMemory"))
	ev.GenerateDone(server.Timing{}, errors.New("client disconnected, generation aborted: broken pipe"))
	ev.GenerateDone(server.Timing{}, context.Canceled)
	fails := b.Failures()
	if len(fails) != 1 || fails[0].Kind != "generate" || !strings.Contains(fails[0].Hint, "ran out of memory") {
		t.Fatalf("failures %+v", fails)
	}
}

func TestBridgeHostsAndListening(t *testing.T) {
	b := testBridge(t) // -local-only
	st := b.Status()
	if strings.Join(st.Hosts, ",") != "localhost" || len(st.Listening) != 2 || !strings.HasPrefix(st.Listening[0], "127.0.0.1:") {
		t.Fatalf("hosts %v, listening %v", st.Hosts, st.Listening)
	}
	b.base.host = "192.168.7.7"
	if h := b.hosts(); strings.Join(h, ",") != "192.168.7.7" {
		t.Fatalf("specific host: %v", h)
	}
	b.base.host = ""
	if h := b.hosts(); h[len(h)-1] != "localhost" {
		t.Fatalf("all interfaces: %v", h)
	}
}

func TestBridgeReport(t *testing.T) {
	b := testBridge(t)
	b.Use(tui.Choice{Fake: true})
	b.RecordFailure("download", errors.New("HTTP 401: this file needs a login"))
	path, err := b.Report(context.Background(), []diag.Section{{Title: "Dashboard", Lines: []string{"generations: 0 done"}}})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	text := string(data)
	for _, want := range []string{"== System ==", "== Model ==", "engine: fake", "health: ready", "== Network ==",
		"connect to: localhost", "== Dashboard ==", "download: HTTP 401", "likely cause: The file needs an account"} {
		if !strings.Contains(text, want) {
			t.Errorf("report missing %q", want)
		}
	}
}

func TestDownloadFailureDoesNotBorrowSDServerOutput(t *testing.T) {
	b := testBridge(t)
	b.tail.Write([]byte("ggml_vulkan: ErrorOutOfDeviceMemory\n")) // unrelated sd-server trouble
	b.RecordFailure(diag.KindDownload, errors.New("HTTP 404 from huggingface.co"))
	f := b.Failures()[0]
	if len(f.Output) != 0 || strings.Contains(f.Hint, "memory") {
		t.Fatalf("download failure took sd-server's output or hint: %+v", f)
	}
}

func TestBridgeRestartAppliesSafeMode(t *testing.T) {
	b := testBridge(t)
	if err := b.Restart(); err == nil {
		t.Fatal("restart without a model should fail")
	}
	b.Use(tui.Choice{Fake: true})
	b.SetMode(tui.ModeCPU)
	if st := b.Status(); st.Mode != tui.ModeNormal || st.ModeNext != tui.ModeCPU {
		t.Fatalf("before restart: %+v", st)
	}
	if err := b.Restart(); err != nil {
		t.Fatal(err)
	}
	if st := b.Status(); st.Mode != tui.ModeCPU || st.Engine != "fake" {
		t.Fatalf("after restart: %+v", st)
	}
}

func TestGPUInUse(t *testing.T) {
	for _, tc := range []struct {
		c    config
		want string
	}{
		{config{engine: "fake"}, "none"},
		{config{engine: "sdserver"}, "none"}, // external sd-server
		{config{engine: "sdserver", model: "m.gguf", mode: tui.ModeNormal}, "default"},
		{config{engine: "sdserver", model: "m.gguf", mode: tui.ModeSafe}, "default"},
		{config{engine: "sdserver", model: "m.gguf", mode: tui.ModeIGPU}, "integrated"},
		{config{engine: "sdserver", model: "m.gguf", mode: tui.ModeCPU}, "cpu"},
		{config{engine: "sdserver", model: "m.gguf", sdArgs: []string{"--backend", "cpu"}}, "custom"},
		{config{engine: "sdserver", model: "m.gguf", sdArgs: []string{"--backend=vulkan1"}}, "custom"},
	} {
		if got := gpuInUse(tc.c); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.c, got, tc.want)
		}
	}
}

func TestNoFitMarksWithACustomBackend(t *testing.T) {
	if gpuMemory(nil) == nil || gpuMemory([]string{"--vae-tiling"}) == nil {
		t.Fatal("the marks should be on without a --backend argument")
	}
	for _, args := range [][]string{{"--backend", "cpu"}, {"--backend=vulkan1"}} {
		if gpuMemory(args) != nil {
			t.Errorf("%q: the marks should be off", args)
		}
	}
}

func TestUseAfterCloseStartsNothing(t *testing.T) {
	b := testBridge(t)
	b.Close()
	if err := b.Use(tui.Choice{Fake: true}); !errors.Is(err, errShuttingDown) {
		t.Fatalf("Use after Close: %v", err)
	}
	if err := b.Health(context.Background()); err == nil {
		t.Fatal("an engine was set after Close")
	}
}

func TestSwitchToAMissingModelIsRecorded(t *testing.T) {
	b := testBridge(t)
	b.base.sdServerBin = "/bin/true"
	b.dirs = func() []string { return []string{t.TempDir()} }
	b.tail.Write([]byte("ggml: out of memory\n")) // another model's output
	if err := b.switchTo("gone"); err == nil {
		t.Fatal("switching to a missing model should fail")
	}
	f := b.Failures()
	if len(f) != 1 || f[0].Kind != diag.KindStart || f[0].Model != "gone" {
		t.Fatalf("failures %+v", f)
	}
	if len(f[0].Output) != 0 || strings.Contains(f[0].Hint, "memory") {
		t.Fatalf("the failure borrowed another model's output: %+v", f[0])
	}
}

func TestGeneratedImagesAreSaved(t *testing.T) {
	c := baseConfig()
	c.host, c.localOnly = "127.0.0.1", true
	c.port = freePort(t)
	c.fakeStepDelay = time.Millisecond
	c.saveImages = true
	b := newBridge(c, slog.New(slog.NewTextHandler(io.Discard, nil)), io.Discard, "", nil)
	b.outputsDir = t.TempDir()
	if err := b.Listen(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	if err := b.Use(tui.Choice{Fake: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SelfTest(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Wait for the save to finish, not just for the file to appear.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.gen.WaitKept(ctx); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(b.outputsDir, "images", "*", "*-r*-seed*.png"))
	if len(files) != 1 {
		t.Fatalf("saved images: %v", files)
	}
	data, _ := os.ReadFile(files[0])
	if _, err := png.Decode(bytes.NewReader(data)); err != nil {
		t.Fatalf("not a PNG: %v", err)
	}
}

func TestWriteNewNeverReplacesAFile(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "221519-r1-seed42")
	var paths []string
	for _, data := range []string{"first", "second", "third"} {
		p, err := writeNew(stem, ".png", []byte(data))
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	want := []string{stem + ".png", stem + "-2.png", stem + "-3.png"}
	for i, p := range paths {
		if p != want[i] {
			t.Fatalf("paths %v, want %v", paths, want)
		}
	}
	if data, _ := os.ReadFile(want[0]); string(data) != "first" {
		t.Fatalf("the first file was replaced: %q", data)
	}
}

func TestUpscalerBackendFollowsTheMode(t *testing.T) {
	for _, tc := range []struct {
		mode tui.GPUMode
		args []string
		want string
	}{
		{tui.ModeNormal, nil, ""},
		{tui.ModeSafe, nil, ""},
		{tui.ModeCPU, nil, "cpu"},
		{tui.ModeIGPU, nil, "vulkan1"},
		{tui.ModeNormal, []string{"--backend", "vulkan0"}, "vulkan0"},
		{tui.ModeCPU, []string{"--backend", "cpu"}, "cpu"},
		{tui.ModeNormal, []string{"--backend", "vulkan0", "--backend", "cpu"}, "cpu"}, // the last one wins
		{tui.ModeNormal, []string{"--backend", "vae=cpu"}, ""},
	} {
		c := baseConfig()
		c.mode, c.sdArgs, c.igpuBackend = tc.mode, tc.args, "vulkan1"
		if got := upscalerBackend(c); got != tc.want {
			t.Errorf("%s %v: %q, want %q", tc.mode, tc.args, got, tc.want)
		}
	}
}

func TestUpscalerIDsAreUnique(t *testing.T) {
	got := uniqueNames([]string{"/a/upscalers/4x.pth", "/a/upscalers/4x.safetensors", "/b/upscalers/4x.pth", "/a/upscalers/4x-2.pth"})
	want := []string{"4x", "4x-2", "4x-3", "4x-2-2"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ids %v, want %v", got, want)
		}
	}
}

func TestUpscalerTokensAreASCIIAndFollowTheFile(t *testing.T) {
	a := upscalerToken("/Users/Jürgen/models/upscalers/Ultra Schärfe.pth")
	b := upscalerToken("/Users/Jürgen/models/upscalers/Ultra Schärfe.safetensors")
	if !regexp.MustCompile(`^upscalers/Ultra_Sch_rfe-[0-9a-f]{8}$`).MatchString(a) {
		t.Fatalf("token %q", a)
	}
	if a == b {
		t.Fatal("two files share a token")
	}
	if upscalerToken("/Users/Jürgen/models/upscalers/Ultra Schärfe.pth") != a {
		t.Fatal("the same file must keep its token")
	}
}

func TestUpscaleFailureIsRecordedWithItsHint(t *testing.T) {
	b := testBridge(t)
	b.tail.Write([]byte("[E] unsupported image upscaler weights: 'x2plus.pth'\n"))
	(&failureEvents{Events: server.NoEvents{}, b: b}).UpscaleFailed("r5", errors.New("sd-server upscale failed: upscaler loading failed"))
	f := b.Failures()
	if len(f) != 1 || f[0].Kind != diag.KindUpscale || !strings.Contains(f[0].Error, "r5") || !strings.Contains(f[0].Hint, "cannot use this upscaler") {
		t.Fatalf("failures %+v", f)
	}
}

func TestRefusedUpscaleBorrowsNoOutput(t *testing.T) {
	b := testBridge(t)
	b.tail.Write([]byte("[E] unsupported image upscaler weights: 'x2plus.pth'\n"))
	refused := fmt.Errorf("%w: unknown upscaler %q", engine.ErrUpscaleRequest, "upscalers/gone")
	(&failureEvents{Events: server.NoEvents{}, b: b}).UpscaleFailed("r6", refused)
	f := b.Failures()
	if len(f) != 1 || len(f[0].Output) != 0 || strings.Contains(f[0].Hint, "cannot use this upscaler") {
		t.Fatalf("a refused upscale borrowed sd-server's output: %+v", f)
	}
}

func TestLANAddressesAreListedOnceInAWhile(t *testing.T) {
	c := baseConfig()
	b := newBridge(c, slog.New(slog.NewTextHandler(io.Discard, nil)), io.Discard, "", nil)
	calls := 0
	b.lanAddrs = func() []string { calls++; return []string{"192.168.1.20"} }
	for i := 0; i < 20; i++ {
		b.Status()
	}
	if calls != 1 {
		t.Fatalf("listed the interfaces %d times for 20 Status calls", calls)
	}
	if got := b.addrs(); len(got) != 1 || got[0] != "192.168.1.20" {
		t.Fatalf("addrs %v", got)
	}
}

func TestUpscaledImagesAreSaved(t *testing.T) {
	c := baseConfig()
	c.host, c.localOnly = "127.0.0.1", true
	c.port = freePort(t)
	c.saveImages = true
	b := newBridge(c, slog.New(slog.NewTextHandler(io.Discard, nil)), io.Discard, "", nil)
	b.outputsDir = t.TempDir()
	if err := b.Listen(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	if err := b.Use(tui.Choice{Fake: true}); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1:"+strconv.Itoa(c.port)+"/upscale", bytes.NewReader(make([]byte, 4*3*3)))
	req.Header.Set("X-Image-Width", "4")
	req.Header.Set("X-Image-Height", "3")
	req.Header.Set("X-Upscaler-Path", "fake-4x")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	sent, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := b.gen.WaitKept(ctx); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(b.outputsDir, "images", "*", "*-r*-upscaled.jpg"))
	if len(files) != 1 {
		t.Fatalf("saved upscales: %v", files)
	}
	if data, _ := os.ReadFile(files[0]); !bytes.Equal(data, sent) {
		t.Fatal("the copy differs from the JPEG sent")
	}
}

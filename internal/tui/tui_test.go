package tui

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	dl "github.com/olecve/dreambridge/internal/download"
	"github.com/olecve/dreambridge/internal/modelinfo"
	"github.com/olecve/dreambridge/internal/server"
)

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]|\x1b\][^\x07]*\x07`)

func visible(s string) string { return ansiRe.ReplaceAllString(s, "") }

func fixedState() *State {
	s := NewState()
	t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return t0 }
	return s
}

func TestStateWriteSplitsLines(t *testing.T) {
	s := NewState()
	s.Write([]byte("first\nsec"))
	s.Write([]byte("ond\r\n\n  \nthird"))
	if got := s.LastLogs(10); strings.Join(got, "|") != "first|second" {
		t.Fatalf("logs = %q", got)
	}
	s.Write([]byte("\n"))
	if got := s.LastLogs(1); got[0] != "third" {
		t.Fatalf("last log = %q", got)
	}
}

func TestStateLogsAreCapped(t *testing.T) {
	s := NewState()
	for i := 0; i < maxLogLines+50; i++ {
		s.Write([]byte("line\n"))
	}
	if n := len(s.LastLogs(maxLogLines * 2)); n != maxLogLines {
		t.Fatalf("kept %d lines", n)
	}
}

func TestRequestSkipsHealthPolling(t *testing.T) {
	s := fixedState()
	req := func(ip, method, path string, status int, took time.Duration) {
		s.Request(server.RequestInfo{ID: "r1", RemoteIP: ip, Method: method, Path: path, Status: status, Took: took})
	}
	req("10.0.0.2", "GET", "/health", 200, time.Millisecond)
	req("10.0.0.2", "GET", "/status", 200, time.Millisecond)
	req("10.0.0.2", "GET", "/health", 503, time.Millisecond)
	req("10.0.0.2", "POST", "/generate", 200, 2*time.Second)
	req("::1", "POST", "/select", 200, time.Millisecond)
	snap := s.snapshot()
	if len(snap.requests) != 3 || !strings.Contains(snap.requests[2], "localhost") {
		t.Fatalf("loopback not shown as localhost: %q", snap.requests)
	}
	snap.requests = snap.requests[:2]
	if len(snap.requests) != 2 || !strings.Contains(snap.requests[1], "/generate") || !strings.Contains(snap.requests[1], "2.0s") {
		t.Fatalf("requests = %q", snap.requests)
	}
}

func TestBar(t *testing.T) {
	if got := bar(5, 10, 10); got != "█████░░░░░" {
		t.Fatalf("bar = %q", got)
	}
	if got := bar(3, 0, 4); got != "░░░░" {
		t.Fatalf("bar with no total = %q", got)
	}
}

func modelsDir(t *testing.T) string {
	dir := t.TempDir()
	for _, name := range []string{"b.gguf", "a.safetensors", "notes.txt", "sub/c.ckpt"} {
		path := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte("x"), 0o644)
	}
	return dir
}

func TestFindModels(t *testing.T) {
	dir := modelsDir(t)
	got := FindModels([]string{dir, dir, filepath.Join(dir, "missing")})
	var names []string
	for _, m := range got {
		names = append(names, filepath.Base(m.Path))
	}
	if strings.Join(names, ",") != "a.safetensors,b.gguf,c.ckpt" {
		t.Fatalf("models = %v", names)
	}
}

func TestFindFile(t *testing.T) {
	dir := modelsDir(t)
	if got := FindFile([]string{filepath.Join(dir, "nope"), dir, filepath.Join(dir, "b.gguf")}); filepath.Base(got) != "b.gguf" {
		t.Fatalf("FindFile = %q", got)
	}
	if got := FindFile([]string{filepath.Join(dir, "nope")}); got != "" {
		t.Fatalf("FindFile = %q, want empty", got)
	}
}

// fakeDownload saves a small file into dir and records what it was asked for.

func TestCatalogEntriesAreComplete(t *testing.T) {
	for _, c := range Catalog {
		if c.Name == "" || c.File == "" || c.URL == "" || c.Size <= 0 || c.GPUNeed <= 0 {
			t.Errorf("incomplete catalog entry: %+v", c)
		}
	}
}

func TestUpscalersAreListedApartFromModels(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "upscalers"), 0o755)
	for _, f := range []string{"model.gguf", "upscalers/RealESRGAN_x4plus.pth", "upscalers/4x.safetensors", "upscalers/notes.txt"} {
		os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644)
	}
	models := FindModels([]string{dir})
	if len(models) != 1 || filepath.Base(models[0].Path) != "model.gguf" {
		t.Fatalf("models %+v: upscalers must not be offered as models", models)
	}
	ups := FindUpscalers([]string{dir, dir})
	if len(ups) != 2 || filepath.Base(ups[0].Path) != "4x.safetensors" || filepath.Base(ups[1].Path) != "RealESRGAN_x4plus.pth" {
		t.Fatalf("upscalers %+v", ups)
	}
}

func TestUpscalerCatalogEntriesAreComplete(t *testing.T) {
	if len(UpscalerCatalog) == 0 {
		t.Fatal("no upscalers to download")
	}
	for _, c := range UpscalerCatalog {
		if c.Name == "" || c.URL == "" || c.Size <= 0 || filepath.Ext(c.File) != ".pth" && filepath.Ext(c.File) != ".safetensors" {
			t.Errorf("incomplete upscaler entry: %+v", c)
		}
	}
}

func TestUpscalerLinksOutsideTheModelsFolderAreSkipped(t *testing.T) {
	dir := t.TempDir()
	models := filepath.Join(dir, "models")
	os.MkdirAll(filepath.Join(models, "upscalers"), 0o755)
	outside := filepath.Join(dir, "elsewhere.pth")
	os.WriteFile(outside, []byte("x"), 0o644)
	os.WriteFile(filepath.Join(models, "kept.pth"), []byte("x"), 0o644)
	if err := os.Symlink(outside, filepath.Join(models, "upscalers", "outside.pth")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	os.Symlink(filepath.Join(models, "kept.pth"), filepath.Join(models, "upscalers", "inside.pth"))
	ups := FindUpscalers([]string{models})
	if len(ups) != 1 || filepath.Base(ups[0].Path) != "inside.pth" {
		t.Fatalf("upscalers %+v: only links inside the models folder load", ups)
	}
}

// Every upscaler offered for download must pass the downloader's type check.
func TestUpscalerCatalogFilesAreUpscalerTypes(t *testing.T) {
	for _, c := range UpscalerCatalog {
		if !dl.UpscalerExts[strings.ToLower(filepath.Ext(c.File))] {
			t.Errorf("%s: the downloader refuses %s", c.Name, c.File)
		}
	}
}

func TestLoRAsAreListedApartFromModels(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "loras", "pixel"), 0o755)
	for _, f := range []string{"model.gguf", "loras/zx.safetensors", "loras/pixel/pixel-art-xl.safetensors", "loras/readme.txt"} {
		os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644)
	}
	if models := FindModels([]string{dir}); len(models) != 1 || filepath.Base(models[0].Path) != "model.gguf" {
		t.Fatalf("models %+v: LoRAs must not be offered as models", models)
	}
	folder, loras := FindLoRAs([]string{t.TempDir(), dir})
	if folder != filepath.Join(dir, "loras") || len(loras) != 2 || loras[0].Rel != "pixel/pixel-art-xl.safetensors" || loras[1].Rel != "zx.safetensors" {
		t.Fatalf("folder %q, loras %+v", folder, loras)
	}
}

func TestLoRACatalogFilesAreLoRATypes(t *testing.T) {
	for _, c := range LoRACatalog {
		if c.Name == "" || c.URL == "" || c.Size <= 0 || !dl.LoRAExts[strings.ToLower(filepath.Ext(c.File))] {
			t.Errorf("bad LoRA entry: %+v", c)
		}
	}
}

func TestLoRAsInASymlinkedFolderAreFound(t *testing.T) {
	dir := t.TempDir()
	shared := filepath.Join(dir, "shared-loras")
	os.MkdirAll(shared, 0o755)
	os.WriteFile(filepath.Join(shared, "zx.safetensors"), []byte("x"), 0o644)
	models := filepath.Join(dir, "models")
	os.MkdirAll(models, 0o755)
	if err := os.Symlink(shared, filepath.Join(models, "loras")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if _, loras := FindLoRAs([]string{models}); len(loras) != 1 || loras[0].Rel != "zx.safetensors" {
		t.Fatalf("loras %+v", loras)
	}
}

func TestLoRAFamilyCacheNoticesAReplacedFile(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.safetensors"), filepath.Join(dir, "b.safetensors")
	writeHeader := func(path string, context int64) {
		h := map[string]any{"lora_unet_x_attn2_to_k.lora_down.weight": map[string]any{"dtype": "F16", "shape": []int64{8, context}, "data_offsets": []int{0, 0}}}
		raw, _ := json.Marshal(h)
		buf := make([]byte, 8)
		binary.LittleEndian.PutUint64(buf, uint64(len(raw)))
		os.WriteFile(path, append(buf, raw...), 0o644)
	}
	writeHeader(a, 768)
	writeHeader(b, 2048) // same size: only the width differs
	link := filepath.Join(dir, "active.safetensors")
	if err := os.Symlink(a, link); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if f := loraFamilyOf(link); f != modelinfo.SD15 {
		t.Fatalf("first: %q", f)
	}
	stA, _ := os.Stat(a)
	os.Chtimes(b, stA.ModTime(), stA.ModTime()) // same size and time
	os.Remove(link)
	os.Symlink(b, link)
	if f := loraFamilyOf(link); f != modelinfo.SDXL {
		t.Fatalf("after re-pointing the link: %q, want SDXL", f)
	}
}

func TestSpeedMeterIgnoresResumedBytesAndFallsWhenStalled(t *testing.T) {
	var s speedMeter
	t0 := time.Unix(1000, 0)
	// Resumed at 5 GB: the first reading is the starting point, not speed.
	s.add(t0, 5<<30)
	s.add(t0.Add(time.Second), 5<<30+10<<20)
	s.add(t0.Add(2*time.Second), 5<<30+20<<20)
	rate, ok := s.rate(t0.Add(2 * time.Second))
	if !ok || rate < 9<<20 || rate > 11<<20 {
		t.Fatalf("rate %.0f B/s, want about 10 MB/s", rate)
	}
	// No data for 8 seconds: the speed falls.
	rate, _ = s.rate(t0.Add(10 * time.Second))
	if rate > 3<<20 {
		t.Fatalf("rate %.0f B/s after a stall, want it falling", rate)
	}
	// The window forgets old readings: a later burst is measured alone.
	for i := 0; i <= 10; i++ {
		s.add(t0.Add(time.Duration(20+i)*time.Second), 5<<30+20<<20+int64(i)*(1<<20))
	}
	rate, _ = s.rate(t0.Add(30 * time.Second))
	if rate < 0.8*(1<<20) || rate > 1.2*(1<<20) {
		t.Fatalf("rate %.0f B/s, want about 1 MB/s", rate)
	}
}

func TestLargeDownloadsShowProgressInSmallSteps(t *testing.T) {
	total := int64(6938041288) // a 6.5 GB SDXL model
	a, b := humanSize(1<<30+20<<20), humanSize(1<<30+30<<20)
	if a == b {
		t.Fatalf("10 MB of progress past 1 GB is invisible: %s and %s", a, b)
	}
	if got := humanSize(total); got != "6.46 GB" {
		t.Fatalf("size %q", got)
	}
}

func TestSpeedMeterStartsOverWhenTheDownloadDoes(t *testing.T) {
	var s speedMeter
	t0 := time.Unix(2000, 0)
	s.add(t0, 0)
	s.add(t0.Add(time.Second), 500<<20)
	// A retry could not resume and starts the file over.
	s.add(t0.Add(2*time.Second), 0)
	s.add(t0.Add(3*time.Second), 10<<20)
	rate, ok := s.rate(t0.Add(3 * time.Second))
	if !ok || rate < 0 || rate > 11<<20 {
		t.Fatalf("rate %.0f B/s after starting over, want about 10 MB/s", rate)
	}
}

func TestSpeedMeterShowsZeroWhenNothingArrives(t *testing.T) {
	var s speedMeter
	t0 := time.Unix(3000, 0)
	s.add(t0, 0)
	s.add(t0.Add(time.Second), 100<<20) // 100 MB just before a stall
	if rate, ok := s.rate(t0.Add(30 * time.Second)); !ok || rate != 0 {
		t.Fatalf("rate %.0f B/s, %v, 29 s into a stall: want 0", rate, ok)
	}
}

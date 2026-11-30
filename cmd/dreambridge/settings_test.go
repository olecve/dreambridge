package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/olecve/dreambridge/internal/tui"
)

func TestSettingsSurviveASaveAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	want := settings{Mode: tui.ModeCPU, LoRAs: []savedLoRA{{Rel: "pixel/pixel-art-xl.safetensors", Weight: 0.8}}, LastModel: "/models/m.gguf"}
	if err := saveSettings(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := loadSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != want.Mode || len(got.LoRAs) != 1 || got.LoRAs[0] != want.LoRAs[0] || got.LastModel != want.LastModel || got.Version != settingsVersion {
		t.Fatalf("got %+v", got)
	}
	if st, _ := os.Stat(path); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, want owner only", st.Mode().Perm())
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".settings-*")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

func TestMissingOrDamagedSettingsGiveDefaults(t *testing.T) {
	dir := t.TempDir()
	if s, err := loadSettings(filepath.Join(dir, "none.json")); err != nil || s.Mode != "" || len(s.LoRAs) != 0 {
		t.Fatalf("missing: %+v, %v", s, err)
	}
	bad := filepath.Join(dir, "bad.json")
	os.WriteFile(bad, []byte("{not json"), 0o600)
	if s, err := loadSettings(bad); err == nil || s.Mode != "" {
		t.Fatalf("damaged: %+v, %v", s, err)
	}
	odd := filepath.Join(dir, "odd.json")
	os.WriteFile(odd, []byte(`{"gpu_mode":"turbo"}`), 0o600)
	if s, err := loadSettings(odd); err != nil || s.Mode != "" {
		t.Fatalf("an unknown mode should be dropped: %+v, %v", s, err)
	}
}

func TestUserChoicesAreSavedButARunsForcedModeIsNot(t *testing.T) {
	b := testBridge(t)
	path := filepath.Join(t.TempDir(), "settings.json")
	b.restore(path, settings{Mode: tui.ModeCPU})
	// This run was forced into safe mode after a crash: not saved.
	b.initMode(tui.ModeSafe)
	b.SetLoRAs([]tui.LoRA{{Rel: "pixel.safetensors", Weight: 0.7}})
	s, err := loadSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Mode != tui.ModeCPU || len(s.LoRAs) != 1 || s.LoRAs[0].Weight != 0.7 {
		t.Fatalf("saved %+v: the user's CPU only and LoRA, not the forced safe mode", s)
	}
	b.SetMode(tui.ModeIGPU) // the user's choice: saved
	if s, _ := loadSettings(path); s.Mode != tui.ModeIGPU {
		t.Fatalf("saved mode %q", s.Mode)
	}
}

func TestRestoredSettingsComeBack(t *testing.T) {
	b := testBridge(t)
	b.restore(filepath.Join(t.TempDir(), "settings.json"), settings{LoRAs: []savedLoRA{{Rel: "zx.safetensors", Weight: 0.9}}, LastModel: "/m/a.gguf"})
	if got := b.LoRAs(); len(got) != 1 || got[0] != (tui.LoRA{Rel: "zx.safetensors", Weight: 0.9}) {
		t.Fatalf("loras %+v", got)
	}
}

func TestResetSettingsSavesTheDefaults(t *testing.T) {
	b := testBridge(t)
	path := filepath.Join(t.TempDir(), "settings.json")
	b.restore(path, settings{Mode: tui.ModeCPU, LoRAs: []savedLoRA{{Rel: "a.safetensors", Weight: 1}}, LastModel: "/m/a.gguf"})
	b.SetMode(tui.ModeCPU)
	b.ResetSettings()
	s, err := loadSettings(path)
	if err != nil || s.Mode != "" || len(s.LoRAs) != 0 || s.LastModel != "" {
		t.Fatalf("after a reset: %+v, %v", s, err)
	}
	if b.Mode() != tui.ModeNormal || len(b.LoRAs()) != 0 {
		t.Fatalf("mode %q, loras %v", b.Mode(), b.LoRAs())
	}
}

func TestACrashOverridesTheSavedMode(t *testing.T) {
	for saved, want := range map[tui.GPUMode]tui.GPUMode{
		tui.ModeNormal: tui.ModeSafe,
		tui.ModeIGPU:   tui.ModeSafe, // the saved mode may be what crashed
		tui.ModeSafe:   tui.ModeSafe,
		tui.ModeCPU:    tui.ModeCPU, // already uses no GPU
	} {
		c := baseConfig()
		c.mode = saved
		if got, _ := crashMode(c); got != want {
			t.Errorf("saved %q after a crash: %q, want %q", saved, got, want)
		}
	}
	c := baseConfig()
	c.mode, c.set["igpu"] = tui.ModeIGPU, true
	if got, forced := crashMode(c); got != tui.ModeIGPU || forced {
		t.Fatal("a mode flag wins over crash recovery")
	}
}

func TestSettingsStayInDreambridgesFolder(t *testing.T) {
	app := filepath.Join("opt", "dreambridge")
	if got := settingsPathFor(filepath.Join(app, "logs")); got != filepath.Join(app, "settings.json") {
		t.Fatalf("beside the app: %q", got)
	}
	cache := filepath.Join("home", ".cache", "dreambridge") // the fallback: logs go straight in here
	if got := settingsPathFor(cache); got != filepath.Join(cache, "settings.json") {
		t.Fatalf("in the cache: %q, want inside dreambridge's folder", got)
	}
}

func TestConcurrentSavesKeepTheLatestChoice(t *testing.T) {
	b := testBridge(t)
	path := filepath.Join(t.TempDir(), "settings.json")
	b.restore(path, settings{})
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); b.saveSettings() }() // like a model switch saving
		go func(i int) {
			defer wg.Done()
			b.SetLoRAs([]tui.LoRA{{Rel: fmt.Sprintf("l%d.safetensors", i), Weight: 1}})
		}(i)
	}
	wg.Wait()
	b.saveSettings() // whatever the order, the last save has the bridge's state
	s, _ := loadSettings(path)
	if got := b.LoRAs(); len(s.LoRAs) != 1 || s.LoRAs[0].Rel != got[0].Rel {
		t.Fatalf("saved %+v, bridge has %+v", s.LoRAs, got)
	}
}

func TestTheOfflineReportDescribesTheSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	saveSettings(path, settings{Mode: tui.ModeIGPU, LoRAs: []savedLoRA{{Rel: "a.safetensors", Weight: 1}}, LastModel: "/m/x.gguf"})
	if got := offlineSettingsSummary(path); !strings.Contains(got, "gpu mode igpu, 1 LoRAs, last model /m/x.gguf") {
		t.Fatalf("summary %q", got)
	}
	os.WriteFile(path, []byte("{broken"), 0o600)
	if got := offlineSettingsSummary(path); !strings.Contains(got, "damaged") {
		t.Fatalf("a damaged file should say so: %q", got)
	}
}

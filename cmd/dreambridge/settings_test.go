package main

import (
	"os"
	"path/filepath"
	"runtime"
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

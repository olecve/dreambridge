package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/olecve/dreambridge/internal/tui"
)

// settings are the choices made in the terminal UI that should survive a
// restart: the GPU mode, the active LoRAs and the last model started. They
// are saved only when the user changes them, never by command-line flags or
// the automatic safe mode after a crash, which apply to one run.
type settings struct {
	Version   int         `json:"version"`
	Mode      tui.GPUMode `json:"gpu_mode,omitempty"`
	LoRAs     []savedLoRA `json:"loras,omitempty"`
	LastModel string      `json:"last_model,omitempty"`
}

type savedLoRA struct {
	Rel    string  `json:"path"`
	Weight float64 `json:"weight"`
}

const settingsVersion = 1

// settingsPath is settings.json in dreambridge's own folder: next to the
// "logs" folder beside dreambridge, or, when that cannot be written, in the
// dreambridge folder of the user's cache, never the shared cache folder.
func settingsPath() string { return settingsPathFor(logDir()) }

func settingsPathFor(logs string) string {
	dir := logs
	if filepath.Base(dir) == "logs" {
		dir = filepath.Dir(dir) // <app>/logs: beside it, in <app>
	}
	return filepath.Join(dir, "settings.json")
}

// loadSettings reads the settings file. A missing file gives the defaults;
// a damaged one gives the defaults and the error, so the caller can say so.
func loadSettings(path string) (settings, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return settings{}, nil
	}
	if err != nil {
		return settings{}, err
	}
	var s settings
	if err := json.Unmarshal(data, &s); err != nil {
		return settings{}, fmt.Errorf("settings file %s is damaged: %w", path, err)
	}
	if !validMode(s.Mode) {
		s.Mode = ""
	}
	return s, nil
}

func validMode(m tui.GPUMode) bool {
	for _, known := range tui.AllModes {
		if m == known {
			return true
		}
	}
	return m == ""
}

// saveSettings writes the settings file through a temporary file and a
// rename, so a crash mid-write never leaves it half written. It is for the
// owner only, like the other files dreambridge keeps about its user.
func saveSettings(path string, s settings) error {
	s.Version = settingsVersion
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".settings-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // gone after the rename; cleans up on failure
	if err := tmp.Chmod(0o600); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

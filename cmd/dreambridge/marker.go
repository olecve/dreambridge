package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// runMarker is written while dreambridge runs and removed at a clean exit.
// If it is still there at the next start and its process is gone, the
// previous run ended abruptly: the computer crashed or restarted, the power
// went off, or dreambridge was killed.
type runMarker struct {
	PID     int       `json:"pid"`
	Started time.Time `json:"started"`
	Model   string    `json:"model,omitempty"`
	Safe    bool      `json:"safe_mode"`
}

func markerPath() string { return filepath.Join(logDir(), "running.json") }

// writeMarker records this run, or updates the model it uses.
func writeMarker(m runMarker) {
	if err := os.MkdirAll(logDir(), 0o755); err != nil {
		return
	}
	data, _ := json.Marshal(m)
	tmp := markerPath() + ".tmp"
	if os.WriteFile(tmp, data, 0o644) == nil {
		_ = os.Rename(tmp, markerPath())
	}
}

// removeMarker ends this run cleanly. It only removes this run's marker.
func removeMarker() {
	if m, ok := readMarker(); ok && m.PID == os.Getpid() {
		_ = os.Remove(markerPath())
	}
}

func readMarker() (runMarker, bool) {
	var m runMarker
	data, err := os.ReadFile(markerPath())
	if err != nil || json.Unmarshal(data, &m) != nil {
		return m, false
	}
	return m, true
}

// previousUncleanExit returns the marker of a run that did not end cleanly,
// if any. A marker whose process still runs belongs to another dreambridge
// and does not count.
func previousUncleanExit() (runMarker, bool) {
	m, ok := readMarker()
	if !ok || m.PID == os.Getpid() || processAlive(m.PID) {
		return runMarker{}, false
	}
	return m, true
}

// describe explains an unclean exit in one sentence.
func (m runMarker) describe() string {
	model := "no model"
	if m.Model != "" {
		model = "model " + filepath.Base(m.Model)
	}
	safe := "off"
	if m.Safe {
		safe = "on"
	}
	return fmt.Sprintf("dreambridge did not shut down cleanly last time (started %s, %s, safe mode %s): the computer may have crashed or restarted, or dreambridge was killed",
		m.Started.Format("Jan 2 15:04"), model, safe)
}

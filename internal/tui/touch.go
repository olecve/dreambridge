package tui

import (
	"sync"

	tea "charm.land/bubbletea/v2"
)

// Touch and mouse: on a handheld PC there is often no keyboard,
// and Windows Terminal turns taps into mouse clicks and swipes into wheel
// events. Everything the keys do can be reached by tapping.

// keyMsg makes the key press for a key name as the key bar shows it, so a
// tap can do what the key does.
func keyMsg(name string) tea.KeyPressMsg {
	switch name {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "up", "↑":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down", "↓":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "left", "←":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right", "→":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	case "ctrl+u":
		return tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}
	}
	r := []rune(name)
	return tea.KeyPressMsg{Code: r[0], Text: name}
}

// wheel turns a swipe or wheel turn into the up or down key: it moves
// through lists and scrolls the log, the failures and the analysis.
func (m model) wheel(msg tea.MouseWheelMsg) (tea.Model, tea.Cmd) {
	switch msg.Button {
	case tea.MouseWheelUp:
		return m.Update(keyMsg("up"))
	case tea.MouseWheelDown:
		return m.Update(keyMsg("down"))
	}
	return m, nil
}

// footer is the bottom of a screen: lines above the key bar (like the quit
// question) and the key bar's key and label pairs. The view draws it and a
// tap is matched against it, so both always agree.
type footer struct {
	above []string
	pairs []string
}

func (f footer) lines(width int) []string {
	return append(append([]string(nil), f.above...), keyBarLines(width, f.pairs...)...)
}

// footer returns the current screen's footer.
func (m model) footer() footer {
	switch {
	case m.modeMenu:
		return footer{pairs: []string{"↑", "up", "↓", "down", "enter", "choose", "esc", "cancel"}}
	case m.loras != nil:
		return footer{pairs: []string{"↑", "up", "↓", "down", "space", "on/off", "-", "weight -0.1", "+", "weight +0.1", "esc", "close"}}
	case m.screen == screenPicker:
		switch {
		case m.dl != nil:
			return footer{pairs: []string{"esc", "stop download (resume later)", "ctrl+c", "quit"}}
		case m.input != inputNone:
			return footer{pairs: []string{"enter", "ok", "esc", "cancel", "ctrl+u", "clear"}}
		}
		pairs := []string{"↑", "up", "↓", "down", "enter", "choose", "s", "GPU mode", "w", "LoRAs", "r", "rescan"}
		if m.canBack {
			pairs = append(pairs, "esc", "back")
		}
		return footer{pairs: append(pairs, "q", "quit")}
	}
	if m.confirmQuit {
		return footer{above: []string{bannerStyle.Render(" Stop dreambridge and sd-server? ")}, pairs: []string{"y", "yes", "n", "no"}}
	}
	full := "full log"
	if m.logFull {
		full = "dashboard"
	}
	pairs := []string{"t", "test image", "s", "GPU mode", "w", "LoRAs", "d", "report", "o", "outputs", "m", "change model", "l", full}
	if len(m.opt.Backend.Failures()) > 0 {
		pairs = append(pairs, "f", "failures")
	}
	if m.opt.Analyze != nil {
		pairs = append(pairs, "a", "analysis")
	}
	return footer{pairs: append(pairs, "↑", "log up", "↓", "log down", "q", "quit")}
}

// hitMap is what the last drawn screen showed where: its key bar and,
// for a list, the row on each line. View records it and taps are matched
// against it, not against a screen rebuilt at tap time, which may differ
// (a new "f failures" key would shift the keys after it).
type hitMap struct {
	mu     sync.Mutex
	footer footer
	width  int
	height int
	area   hitArea
	rows   map[int]int // screen line: row in the list
}

// hitArea is the list a screen shows, if any.
type hitArea int

const (
	areaNone hitArea = iota
	areaPicker
	areaLoRAs
	areaModes
)

// target is what a tap hits: a key of the key bar, or a row of a list.
type target struct {
	key  string
	area hitArea
	row  int
}

func (h *hitMap) record(f footer, width, height int, area hitArea, rows map[int]int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.footer, h.width, h.height, h.area, h.rows = f, width, height, area, rows
}

// at returns the target at cell x, y of the last drawn screen.
func (h *hitMap) at(x, y int) (target, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	lines := h.footer.lines(h.width)
	top := max(h.height, 1) - len(lines)
	if y >= top {
		if k, ok := keyAt(h.width, h.footer.pairs, y-top-len(h.footer.above), x); ok {
			return target{key: k}, true
		}
		return target{}, false
	}
	if r, ok := h.rows[y]; ok && h.area != areaNone {
		return target{area: h.area, row: r}, true
	}
	return target{}, false
}

// click remembers what a press is on. Nothing happens until the release:
// a press arrives as soon as the finger touches, so acting on it would
// start a model on the first touch of a drag.
func (m model) click(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	m.pressed = nil
	if msg.Button != tea.MouseLeft || m.hits == nil {
		return m, nil
	}
	if t, ok := m.hits.at(msg.X, msg.Y); ok {
		m.pressed = &t
	}
	return m, nil
}

// release completes a tap when the finger lifts on what it pressed; a drag
// that ends elsewhere does nothing.
func (m model) release(msg tea.MouseReleaseMsg) (tea.Model, tea.Cmd) {
	pressed := m.pressed
	m.pressed = nil
	if pressed == nil || m.hits == nil {
		return m, nil
	}
	if t, ok := m.hits.at(msg.X, msg.Y); ok && t == *pressed {
		return m.tapped(t)
	}
	return m, nil
}

// tapped does what a tap on t does: presses a key, or in a list selects
// the row, and on the selected row chooses it, like Enter, so a stray tap
// never starts a model or a download.
func (m model) tapped(t target) (tea.Model, tea.Cmd) {
	if t.key != "" {
		return m.Update(keyMsg(t.key))
	}
	switch {
	case t.area == areaModes && m.modeMenu:
		if t.row == m.modeCursor {
			return m.Update(keyMsg("enter"))
		}
		if m.modeAvailable(AllModes[t.row]) {
			m.modeCursor = t.row
		}
	case t.area == areaLoRAs && m.loras != nil:
		if t.row == m.loras.cursor {
			return m.Update(keyMsg("space")) // a tap on the selected LoRA turns it on or off
		}
		m.loras.cursor = t.row
	case t.area == areaPicker && m.screen == screenPicker && !m.modeMenu && m.loras == nil:
		if t.row == m.cursor {
			return m.Update(keyMsg("enter"))
		}
		m.cursor = t.row
	}
	return m, nil
}

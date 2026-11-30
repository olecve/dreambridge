package tui

import (
	"fmt"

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
	case "pgup":
		return tea.KeyPressMsg{Code: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyPressMsg{Code: tea.KeyPgDown}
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

// footer returns the current screen's footer. While View builds a frame it
// returns the one footer computed for that frame, so the key bar drawn and
// the one taps are matched against are the same, even if a failure is
// recorded meanwhile.
func (m model) footer() footer {
	if m.frameFooter != nil {
		return *m.frameFooter
	}
	return m.liveFooter()
}

// liveFooter builds the footer from the current state.
func (m model) liveFooter() footer {
	switch {
	case m.menu != nil:
		return footer{pairs: []string{"↑", "up", "↓", "down", "enter", "choose", "esc", "back"}}
	case m.modeMenu:
		return footer{pairs: []string{"↑", "up", "↓", "down", "enter", "choose", "esc", "cancel"}}
	case m.loras != nil:
		return footer{pairs: []string{"↑", "up", "↓", "down", "enter", "on/off", "-", "weight -0.1", "+", "weight +0.1", "esc", "back"}}
	case m.screen == screenPicker:
		switch {
		case m.dl != nil:
			return footer{pairs: []string{"esc", "stop download (resume later)", "ctrl+c", "quit"}}
		case m.input != inputNone:
			return footer{pairs: []string{"enter", "ok", "esc", "cancel", "ctrl+u", "clear"}}
		case m.confirmReset:
			return footer{above: []string{bannerStyle.Render(" Reset settings to defaults: normal GPU mode, no LoRAs, no last model? ")}, pairs: []string{"y", "yes", "n", "no"}}
		}
		// The main keys; everything else is in the menu (?).
		pairs := []string{"↑", "up", "↓", "down", "enter", "choose", "?", "menu"}
		if m.getView || m.canBack {
			pairs = append(pairs, "esc", "back")
		}
		return footer{pairs: append(pairs, "q", "quit")}
	}
	if m.confirmQuit {
		return footer{above: []string{bannerStyle.Render(" Stop dreambridge and sd-server? ")}, pairs: []string{"y", "yes", "n", "no"}}
	}
	if m.showFails || m.showAnalysis || m.logFull {
		// The same Back everywhere, wide enough to tap, and page keys for
		// long text.
		return footer{pairs: []string{"esc", "back", "↑", "up", "↓", "down", "pgup", "page up", "pgdown", "page down"}}
	}
	// The main keys, the same however many failures: the rest, the
	// diagnostics included, is in the menu (?).
	return footer{pairs: []string{"t", "test image", "m", "change model", "?", "menu", "q", "quit"}}
}

// hitMap is what one drawn frame shows where: its key bar and, for a
// list, the row on each line. View builds it with the frame, and the
// frame's OnMouse matches taps against it: Bubble Tea calls OnMouse with
// the frame last flushed to the screen, so a tap always means what the
// user saw, even if newer state (a new "f failures" key that shifts the
// keys after it) is not drawn yet. It is not changed once built.
type hitMap struct {
	footer footer
	width  int
	height int
	area   hitArea
	rows   map[int]int    // screen line: row in the list
	ids    map[int]string // screen line: what the row is, see target.id
}

// hitArea is the list a screen shows, if any.
type hitArea int

const (
	areaNone hitArea = iota
	areaPicker
	areaLoRAs
	areaModes
	areaMenu
)

// target is what a tap hits: a key of the key bar, or a row of a list.
// id names what the row shows (a file, a link, a mode), so a release after
// a rescan that put another item on the same row does not choose it.
type target struct {
	key  string
	area hitArea
	row  int
	id   string
}

// at returns the target at cell x, y of the frame.
func (h *hitMap) at(x, y int) (target, bool) {
	lines := h.footer.lines(h.width)
	top := max(h.height, 1) - len(lines)
	if y >= top {
		if k, ok := keyAt(h.width, h.footer.pairs, y-top-len(h.footer.above), x); ok {
			return target{key: k}, true
		}
		return target{}, false
	}
	if r, ok := h.rows[y]; ok && h.area != areaNone {
		return target{area: h.area, row: r, id: h.ids[y]}, true
	}
	return target{}, false
}

// Taps, as the frame's OnMouse sees them: what was pressed or released,
// and the mouse button.
type (
	tapPressMsg struct {
		target target
		ok     bool
		button tea.MouseButton
	}
	tapReleaseMsg struct {
		target target
		ok     bool
		button tea.MouseButton
	}
)

// onMouse is the frame's OnMouse: it turns presses and releases into tap
// messages for the target under them in this frame.
func (h *hitMap) onMouse(msg tea.MouseMsg) tea.Cmd {
	mm := msg.Mouse()
	t, ok := h.at(mm.X, mm.Y)
	switch msg.(type) {
	case tea.MouseClickMsg:
		return func() tea.Msg { return tapPressMsg{t, ok, mm.Button} }
	case tea.MouseReleaseMsg:
		return func() tea.Msg { return tapReleaseMsg{t, ok, mm.Button} }
	}
	return nil
}

// pressedOn remembers what a press is on. Nothing happens until the
// release: a press arrives as soon as the finger touches, so acting on it
// would start a model on the first touch of a drag.
func (m model) pressedOn(msg tapPressMsg) (tea.Model, tea.Cmd) {
	m.pressed = nil
	if msg.button == tea.MouseLeft && msg.ok {
		t := msg.target
		m.pressed = &t
	}
	return m, nil
}

// releasedOn completes a tap when the finger lifts on what it pressed; a
// drag that ends elsewhere does nothing.
func (m model) releasedOn(msg tapReleaseMsg) (tea.Model, tea.Cmd) {
	if msg.button != tea.MouseLeft && msg.button != tea.MouseNone {
		// Another button let go while the left one is still down; some
		// terminals do not say which button, and those releases count.
		return m, nil
	}
	pressed := m.pressed
	m.pressed = nil
	if pressed != nil && msg.ok && msg.target == *pressed {
		return m.tapped(msg.target)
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
	case t.area == areaMenu && m.menu != nil:
		if t.row == m.menu.cursor {
			return m.runMenuEntry(t.row)
		}
		m.menu.cursor = t.row
	case t.area == areaPicker && m.screen == screenPicker && !m.modeMenu && m.loras == nil && m.menu == nil && !m.confirmReset:
		if t.row == m.cursor {
			return m.Update(keyMsg("enter"))
		}
		m.cursor = t.row
	}
	return m, nil
}

// itemID names a picker item for target.id: its file or link, or its kind.
func itemID(it item) string {
	switch it.kind {
	case itemLocal, itemUpscaler, itemLoRA:
		return it.path
	case itemCatalog, itemUpscalerCatalog, itemLoRACatalog:
		return it.cat.URL
	}
	return fmt.Sprint("kind ", int(it.kind))
}

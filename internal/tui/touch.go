package tui

import tea "charm.land/bubbletea/v2"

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

// click handles a tap: on the key bar it presses the key under it.
func (m model) click(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	if msg.Button != tea.MouseLeft {
		return m, nil
	}
	f := m.footer()
	lines := f.lines(m.width)
	top := max(m.height, 1) - len(lines)
	if msg.Y >= top {
		if k, ok := keyAt(m.width, f.pairs, msg.Y-top-len(f.above), msg.X); ok {
			return m.Update(keyMsg(k))
		}
		return m, nil
	}
	return m.clickRow(msg.Y)
}

// clickRow handles a tap above the key bar. In a list, the first tap on a
// row selects it and a tap on the selected row chooses it, like Enter, so
// a stray tap never starts a model or a download.
func (m model) clickRow(y int) (tea.Model, tea.Cmd) {
	switch {
	case m.modeMenu:
		if i, ok := m.modeMenuLayout(y); ok {
			if i == m.modeCursor {
				return m.Update(keyMsg("enter"))
			}
			if m.modeAvailable(AllModes[i]) {
				m.modeCursor = i
			}
		}
		return m, nil
	case m.loras != nil:
		_, rowAt := m.loraMenuLayout()
		if i, ok := rowAt[y]; ok {
			if i == m.loras.cursor {
				return m.Update(keyMsg("space")) // a tap on the selected LoRA turns it on or off
			}
			m.loras.cursor = i
		}
		return m, nil
	case m.screen == screenPicker && m.dl == nil && m.input == inputNone:
		_, _, itemAt := m.pickerLayout()
		it, ok := itemAt[y]
		if !ok {
			return m, nil
		}
		if it == m.cursor {
			return m.Update(keyMsg("enter"))
		}
		m.cursor = it
	}
	return m, nil
}

// modeMenuLayout returns the GPU mode on screen line y of the mode menu: the
// title and a blank line come first, then one line per mode.
func (m model) modeMenuLayout(y int) (int, bool) {
	i := y - 2
	return i, i >= 0 && i < len(AllModes)
}

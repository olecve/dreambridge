package tui

import tea "charm.land/bubbletea/v2"

// Touch and mouse: on a handheld like the ROG Ally there is no keyboard,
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

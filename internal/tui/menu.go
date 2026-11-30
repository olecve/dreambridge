package tui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"
)

// The menu (?): every action of the current screen, in one list that can be
// tapped, so the key bar keeps only the main keys. Each entry does what its
// key does, and the key still works on its own.

// menuEntry is one action: the key it presses, and what it does.
type menuEntry struct {
	key, label, note string
	heading          string // a group heading shown above it, if any
}

type actionMenu struct {
	entries []menuEntry
	cursor  int
}

// menuEntries are the current screen's actions.
func (m model) menuEntries() []menuEntry {
	if m.screen == screenPicker {
		return []menuEntry{
			{key: "s", label: "GPU mode", note: "for crashes or a slow GPU"},
			{key: "w", label: "LoRAs", note: "on or off, and their weights"},
			{key: "g", label: "Get models, LoRAs and upscalers", note: "downloads and pasted links"},
			{key: "r", label: "Rescan the model folders", note: "after adding files by hand"},
			{key: "x", label: "Reset settings", note: "GPU mode, LoRAs, last model"},
			{key: "q", label: "Quit"},
		}
	}
	entries := []menuEntry{
		{key: "s", label: "GPU mode", note: "restarts the model"},
		{key: "w", label: "LoRAs", note: "on or off, and their weights"},
		{key: "m", label: "Change model", note: "clients stay connected"},
		{key: "t", label: "Test image", note: "one image into the outputs"},
		{key: "o", label: "Open the outputs folder", note: "images and reports"},
		{key: "l", label: "Full log", heading: "Diagnostics"},
	}
	if len(m.opt.Backend.Failures()) > 0 {
		entries = append(entries, menuEntry{key: "f", label: "Failures", note: "with sd-server's output"})
	}
	if m.opt.Analyze != nil {
		entries = append(entries, menuEntry{key: "a", label: "Analysis", note: "readings and the last runs"})
	}
	return append(entries,
		menuEntry{key: "d", label: "Save a diagnostics report", note: "into the outputs, to send"},
		menuEntry{key: "q", label: "Quit"})
}

func (m model) openMenu() model {
	m.menu = &actionMenu{entries: m.menuEntries()}
	return m
}

func (m model) menuKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	mn := m.menu
	switch msg.String() {
	case "esc", "?":
		m.menu = nil
	case "up", "k":
		if mn.cursor > 0 {
			mn.cursor--
		}
	case "down", "j", "tab":
		if mn.cursor < len(mn.entries)-1 {
			mn.cursor++
		}
	case "enter", "space":
		return m.runMenuEntry(mn.cursor)
	default:
		// An entry's own key works in the menu too.
		for i, e := range mn.entries {
			if e.key == msg.String() {
				return m.runMenuEntry(i)
			}
		}
	}
	return m, nil
}

// runMenuEntry closes the menu and presses the entry's key.
func (m model) runMenuEntry(i int) (tea.Model, tea.Cmd) {
	key := m.menu.entries[i].key
	m.menu = nil
	return m.Update(keyMsg(key))
}

// menuLayout draws the menu, and which entry each line shows. On a short
// screen the entries scroll with the cursor, so the selected one is always
// shown, and only the rows on screen can be tapped.
func (m model) menuLayout() ([]string, map[int]int) {
	lines := []string{titleStyle.Render("dreambridge") + "  " + boldStyle.Render("Menu"), ""}
	var body []string
	var entryAt []int // body line: its entry, or -1
	cursorLine := 0
	for i, e := range m.menu.entries {
		if e.heading != "" {
			body, entryAt = append(body, "", dimStyle.Render(e.heading)), append(entryAt, -1, -1)
		}
		row := fmt.Sprintf("%s  %-30s %s", keyStyle.Render(" "+e.key+" "), e.label, dimStyle.Render(e.note))
		if i == m.menu.cursor {
			row, cursorLine = cursorStyle.Render("› ")+row, len(body)
		} else {
			row = "  " + row
		}
		body, entryAt = append(body, fit(row, m.width)), append(entryAt, i)
	}
	room := max(m.height, 1) - len(lines) - len(m.footer().lines(m.width))
	shown, first := scrollWindowAt(body, cursorLine, room)
	rows := map[int]int{}
	for r := range shown {
		if e := entryAt[first+r]; e >= 0 && !hasMoreLine(len(shown), r, first, len(body)) {
			rows[len(lines)+r] = e
		}
	}
	return append(lines, shown...), rows
}

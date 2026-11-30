package tui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// ANSI 16-color palette numbers, so the UI follows the terminal's theme.
var (
	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("4"))
	boldStyle   = lipgloss.NewStyle().Bold(true)
	dimStyle    = lipgloss.NewStyle().Faint(true)
	cursorStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("4"))
	okStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	warnStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	errStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	addrStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	keyStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("0")).Background(lipgloss.Color("7"))
	bannerStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#1c1c1c")).Background(lipgloss.Color("#ffaf00"))
)

// keyBar renders "key label" pairs, cut to width.
func keyBar(width int, pairs ...string) string {
	lines := keyBarLines(width, pairs...)
	if len(lines) == 0 {
		return ""
	}
	return lines[0]
}

// keyZone is where one key of a key bar is drawn: line, and cells x0 to x1
// (exclusive), so a tap there can press it.
type keyZone struct {
	key       string
	line, x0  int
	x1        int
	text      string // rendered: the key in its box and the label
	textWidth int
}

// keyZones lays out key and label pairs in lines of at most width cells,
// starting a new line instead of cutting a key off, so every key can be
// seen and tapped.
func keyZones(width int, pairs ...string) []keyZone {
	var zones []keyZone
	line, x := 0, 0
	for i := 0; i+1 < len(pairs); i += 2 {
		text := keyStyle.Render(" "+pairs[i]+" ") + " " + pairs[i+1]
		w := ansi.StringWidth(text)
		if x > 0 {
			if width > 0 && x+2+w > width {
				line, x = line+1, 0
			} else {
				x += 2
			}
		}
		zones = append(zones, keyZone{key: pairs[i], line: line, x0: x, x1: x + w, text: text, textWidth: w})
		x += w
	}
	return zones
}

// keyBarLines draws a key bar, in more than one line when it is wider than
// width.
func keyBarLines(width int, pairs ...string) []string {
	var lines []string
	for _, z := range keyZones(width, pairs...) {
		for len(lines) <= z.line {
			lines = append(lines, "")
		}
		if lines[z.line] != "" {
			lines[z.line] += "  "
		}
		lines[z.line] += z.text
	}
	for i := range lines {
		lines[i] = fit(lines[i], width)
	}
	return lines
}

// keyAt returns the key drawn at cell x of key bar line line, if any.
func keyAt(width int, pairs []string, line, x int) (string, bool) {
	for _, z := range keyZones(width, pairs...) {
		if z.line == line && x >= z.x0 && x < z.x1 {
			return z.key, true
		}
	}
	return "", false
}

// fit cuts a line with ANSI styles to width visible cells.
func fit(line string, width int) string {
	if width <= 0 || ansi.StringWidth(line) <= width {
		return line
	}
	return ansi.Truncate(line, width, "…")
}

func rule(width int) string { return dimStyle.Render(strings.Repeat("─", max(width, 1))) }

// bar is a progress bar of width cells.
func bar(step, total, width int) string {
	if total <= 0 {
		return strings.Repeat("░", width)
	}
	filled := min(width*step/total, width)
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}

func quote(s string) string { return `"` + strings.Join(strings.Fields(s), " ") + `"` }

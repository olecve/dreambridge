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
	var b strings.Builder
	for i := 0; i+1 < len(pairs); i += 2 {
		if i > 0 {
			b.WriteString("  ")
		}
		b.WriteString(keyStyle.Render(" "+pairs[i]+" ") + " " + pairs[i+1])
	}
	return fit(b.String(), width)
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

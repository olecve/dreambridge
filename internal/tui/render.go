package tui

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Info is the fixed part of the dashboard.
type Info struct {
	Version     string
	Engine      string // "fake" or "sd-server"
	Model       string // model file or catalog name
	ControlPort int    // 0 when the control port is off
	GenPort     int
	LocalOnly   bool
	Addrs       []string // LAN addresses, see LANAddrs
	LogPath     string
}

// ANSI styles.
const (
	reset  = "\x1b[0m"
	bold   = "\x1b[1m"
	dim    = "\x1b[2m"
	red    = "\x1b[31m"
	green  = "\x1b[32m"
	yellow = "\x1b[33m"
	cyan   = "\x1b[36m"
)

// span is a piece of text with one style.
type span struct{ text, style string }

type line []span

func plain(s string) line            { return line{{s, ""}} }
func styled(s, style string) line    { return line{{s, style}} }
func (l line) add(s, st string) line { return append(l, span{s, st}) }

// render draws the dashboard as screen lines, each at most cols wide.
func render(info Info, s snapshot, cols, rows int) []string {
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	rule := styled(strings.Repeat("─", cols), dim)
	var out []line

	// Title and engine status.
	title := line{{"dreambridge", bold}, {" " + info.Version, dim}}
	status := engineStatus(info, s)
	out = append(out, padBetween(title, status, cols), rule)

	// Where to connect.
	out = append(out, styled("Connect your web UI or the Local Dream app to:", bold))
	hosts := info.Addrs
	if info.LocalOnly || len(hosts) == 0 {
		hosts = nil
	}
	ports := fmt.Sprintf("generation :%d", info.GenPort)
	if info.ControlPort != 0 {
		ports = fmt.Sprintf("control :%d   ", info.ControlPort) + ports
	}
	for _, h := range hosts {
		out = append(out, line{{"  " + fmt.Sprintf("%-15s ", h), cyan}, {ports, ""}})
	}
	out = append(out, line{{"  " + fmt.Sprintf("%-15s ", "localhost"), cyan}, {ports, ""}})
	if info.LocalOnly {
		out = append(out, styled("  Local only (-local-only): other devices cannot connect.", yellow))
	} else {
		out = append(out, styled("  Other devices: allow dreambridge in the firewall if they cannot connect.", dim))
	}
	if info.Model != "" {
		out = append(out, line{{"Model: ", dim}, {info.Model, ""}})
	}
	if s.selected != "" {
		l := line{{"Client selected: ", dim}, {s.selected, ""}, {"  at " + s.selectedAt.Format("15:04:05"), dim}}
		if s.selectedErr != "" {
			l = l.add("  "+s.selectedErr, red)
		}
		out = append(out, l)
	}
	out = append(out, rule)

	// Current and last generation.
	if s.busy {
		elapsed := s.now.Sub(s.jobStart)
		out = append(out, line{{"Now   ", bold}, {fmt.Sprintf("%dx%d  ", s.width, s.height), ""},
			{bar(s.step, s.total, 20), green}, {fmt.Sprintf(" %d/%d  %s", s.step, s.total, roundDur(elapsed)), ""}})
		out = append(out, line{{"      ", ""}, {quote(s.prompt), dim}})
	} else {
		out = append(out, line{{"Now   ", bold}, {"idle, waiting for requests", dim}})
	}
	switch {
	case s.lastDone.IsZero():
		out = append(out, line{{"Last  ", bold}, {"-", dim}})
	case s.lastErr != "":
		out = append(out, line{{"Last  ", bold}, {"failed: " + s.lastErr, red}})
	default:
		l := line{{"Last  ", bold}, {fmt.Sprintf("%s, %d steps, %s", s.lastSize, s.lastSteps, roundDur(s.lastTook)), ""}}
		if s.lastFirstMs > 0 {
			l = l.add(fmt.Sprintf("  (first step %dms)", s.lastFirstMs), dim)
		}
		out = append(out, l)
	}
	out = append(out, line{{"Total ", bold}, {fmt.Sprintf("%d done, %d failed", s.done, s.failed), ""}})
	out = append(out, rule)

	// The rest of the screen: requests, then logs.
	footer := line{{"Ctrl+C", bold}, {" to quit", dim}}
	if info.LogPath != "" {
		footer = footer.add("   full log: "+info.LogPath, dim)
	}
	free := rows - len(out) - 1 // footer
	reqRows := min(max(free/3, 3), 8)
	logRows := free - reqRows - 3 // two headings and a rule
	if logRows < 1 {
		reqRows, logRows = max(free-4, 0), 1
	}
	out = append(out, styled("Requests", bold))
	reqs := lastN(s.requests, reqRows)
	for _, r := range reqs {
		out = append(out, plain("  "+r))
	}
	for i := len(reqs); i < reqRows; i++ {
		if i == 0 {
			out = append(out, styled("  none yet", dim))
		} else {
			out = append(out, plain(""))
		}
	}
	out = append(out, rule, styled("Log", bold))
	for _, l := range lastN(s.logs, logRows) {
		out = append(out, styled("  "+l, dim))
	}

	// Pad to the bottom and add the footer.
	for len(out) < rows-1 {
		out = append(out, plain(""))
	}
	out = append(out[:min(len(out), rows-1)], footer)

	lines := make([]string, len(out))
	for i, l := range out {
		lines[i] = l.draw(cols)
	}
	return lines
}

func engineStatus(info Info, s snapshot) line {
	label := "engine: " + info.Engine + " "
	switch {
	case !s.healthKnown:
		return line{{label, dim}, {"● checking", yellow}}
	case s.healthErr != nil:
		return line{{label, dim}, {"● not ready", red}}
	case s.busy:
		return line{{label, dim}, {"● generating", cyan}}
	default:
		return line{{label, dim}, {"● ready", green}}
	}
}

// draw renders the line, cut to cols visible characters.
func (l line) draw(cols int) string {
	var b strings.Builder
	left := cols
	for _, sp := range l {
		if left <= 0 {
			break
		}
		text := sp.text
		if n := utf8.RuneCountInString(text); n > left {
			text = string([]rune(text)[:max(left-1, 0)]) + "…"
		}
		left -= utf8.RuneCountInString(text)
		if sp.style != "" {
			b.WriteString(sp.style + text + reset)
		} else {
			b.WriteString(text)
		}
	}
	return b.String()
}

func (l line) width() int {
	n := 0
	for _, sp := range l {
		n += utf8.RuneCountInString(sp.text)
	}
	return n
}

// padBetween puts a on the left and b on the right of a cols-wide line.
func padBetween(a, b line, cols int) line {
	gap := cols - a.width() - b.width()
	if gap < 1 {
		return a.add("  ", "").addLine(b)
	}
	return a.add(strings.Repeat(" ", gap), "").addLine(b)
}

func (l line) addLine(o line) line { return append(l, o...) }

func bar(step, total, width int) string {
	if total <= 0 {
		return strings.Repeat("░", width)
	}
	filled := min(width*step/total, width)
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}

func quote(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return `"` + s + `"`
}

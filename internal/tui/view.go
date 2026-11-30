package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/olecve/dreambridge/internal/diag"
)

func (m model) View() tea.View {
	f := m.liveFooter()
	m.frameFooter = &f // m is View's own copy: this frame only
	var content string
	area, rows, ids := areaNone, map[int]int(nil), map[int]string{}
	switch {
	case m.width == 0:
		content = ""
	case m.modeMenu:
		content = m.viewModeMenu()
		area, rows = areaModes, map[int]int{}
		for i, mode := range AllModes {
			rows[2+i], ids[2+i] = i, string(mode) // after the title and a blank line
		}
	case m.menu != nil:
		var lines []string
		lines, rows = m.menuLayout()
		content, area = m.frame(lines, m.footer().lines(m.width)...), areaMenu
		for y, r := range rows {
			ids[y] = m.menu.entries[r].key
		}
	case m.loras != nil:
		var lines []string
		lines, rows = m.loraMenuLayout()
		content, area = m.frame(lines, m.footer().lines(m.width)...), areaLoRAs
		for y, r := range rows {
			ids[y] = m.loras.files[r].Path
		}
	case m.screen == screenPicker:
		lines, footer, itemAt := m.pickerLayout()
		content = m.frame(lines, footer...)
		if m.dl == nil && m.input == inputNone {
			area, rows = areaPicker, itemAt
			for y, i := range itemAt {
				ids[y] = itemID(m.items[i])
			}
		}
	default:
		content = m.viewRun()
	}
	hits := &hitMap{footer: f, width: m.width, height: m.height, area: area, rows: rows, ids: ids}
	v := tea.NewView(content)
	v.AltScreen = true
	if !m.opt.NoMouse {
		v.MouseMode = tea.MouseModeCellMotion // taps and swipes, see touch.go
		v.OnMouse = hits.onMouse
	}
	v.WindowTitle = "dreambridge"
	return v
}

// frame cuts lines to the screen and pins footer to the last rows.
func (m model) frame(lines []string, footer ...string) string {
	h := max(m.height, 1)
	room := h - len(footer)
	if len(lines) > room {
		lines = lines[:max(room, 0)]
	}
	for len(lines) < room {
		lines = append(lines, "")
	}
	lines = append(lines, footer...)
	for i := range lines {
		lines[i] = fit(lines[i], m.width)
	}
	return strings.Join(lines, "\n")
}

// --- Picker ------------------------------------------------------------------

// pickerLayout draws the picker: its lines, its footer, and which item each
// line shows (by line index), so a tap on a row can choose that item.
func (m model) pickerLayout() (lines, footer []string, itemAt map[int]int) {
	w := m.width
	title := "Choose a model"
	if m.getView {
		title = "Get models, LoRAs and upscalers"
	}
	lines = []string{
		titleStyle.Render("dreambridge") + dimStyle.Render(" "+m.opt.Version) + "  " + boldStyle.Render(title),
		"",
	}
	if m.opt.Notice != "" {
		lines = append(lines, warnStyle.Render("⚠ "+m.opt.Notice), "")
	}
	switch st := m.opt.Backend.Status(); st.ModeNext {
	case ModeSafe, ModeCPU, ModeIGPU:
		label := st.ModeNext.Label()
		if st.ModeNext == ModeIGPU && st.IGPU != "" {
			label += " (" + st.IGPU + ")"
		}
		lines = append(lines, okStyle.Render("GPU mode: "+label)+dimStyle.Render("  ("+st.ModeNext.Explain()+"; s: change)"), "")
	default:
		lines = append(lines, dimStyle.Render("GPU mode: normal  (s: change it if the computer or the graphics driver crashes under load)"), "")
	}
	if m.opt.SDServer == "" {
		lines = append(lines, warnStyle.Render("sd-server not found: only the fake engine can run. Put the stable-diffusion.cpp"),
			warnStyle.Render("files in a \"sdcpp\" folder next to dreambridge, or pass -sd-server-bin."), "")
	}

	listStart, cursorLine := len(lines), len(lines)
	var listItem []int // the item on each list line, -1 for headings and gaps
	heading := ""
	for i, it := range m.items {
		var h string
		switch it.kind {
		case itemLocal:
			h = "Models on this computer"
		case itemCatalog, itemLink:
			h = "Models to download"
		case itemUpscaler, itemUpscalerCatalog:
			h = "Upscalers"
		case itemLoRA, itemLoRACatalog:
			h = "LoRAs"
		default:
			h = "More"
		}
		if h != heading {
			if heading != "" {
				lines = append(lines, "")
				listItem = append(listItem, -1)
			}
			line := dimStyle.Render(h)
			if h == "Models to download" && m.marksShown() {
				line += dimStyle.Render(fmt.Sprintf("  (marks for %s: about %s for models)", m.gpuMemName, gb(m.gpuMem)))
			}
			lines = append(lines, line)
			listItem = append(listItem, -1)
			heading = h
		}
		if i == m.cursor {
			cursorLine = len(lines)
		}
		lines = append(lines, m.itemLine(it, i == m.cursor, w))
		listItem = append(listItem, i)
	}
	listEnd := len(lines)
	if m.dl == nil && m.input == inputNone && m.cursor < len(m.items) {
		if d := m.itemDetail(m.items[m.cursor]); d != "" {
			lines = append(lines, dimStyle.Render("  "+keepEnd(d, w-2)))
		}
	}
	lines = append(lines, "")

	switch {
	case m.dl != nil:
		lines = append(lines, m.downloadLines(w)...)
	case m.input == inputLink:
		lines = append(lines,
			boldStyle.Render("Paste a link")+dimStyle.Render(" (Hugging Face file or page, Civitai download or version page, or a direct link)"),
			"› "+m.inputText+cursorStyle.Render("▌"),
			dimStyle.Render("Set HF_TOKEN or CIVITAI_TOKEN before starting dreambridge for files that need a login."))
	case m.input == inputPath:
		lines = append(lines, boldStyle.Render("Path to a model file")+dimStyle.Render(" (you can drag the file into this window)"),
			"› "+m.inputText+cursorStyle.Render("▌"))
		lines = append(lines, m.pathWarn...)
		if m.note != "" {
			lines = append(lines, errStyle.Render(m.note))
		}
	case m.note != "":
		if m.noteErr {
			lines = append(lines, errStyle.Render(m.note))
		} else {
			lines = append(lines, okStyle.Render(m.note))
		}
	}
	// Under a note too: a note from the GPU mode menu stays while the
	// cursor moves.
	if m.dl == nil && m.input == inputNone {
		if m.cursor < len(m.items) && m.items[m.cursor].kind == itemCatalog {
			c := m.items[m.cursor].cat
			if fits, known := m.fits(c); known && !fits {
				lines = append(lines,
					warnStyle.Render(fmt.Sprintf("Needs about %s of GPU memory; this GPU has about %s, so it will likely fail.", gb(uint64(c.GPUNeed)), gb(m.gpuMem))),
					dimStyle.Render("Choose a model marked fits, or CPU only (s), which works with any model but is slow."))
			}
		}
		if m.cursor < len(m.items) {
			lines = append(lines, m.loraMismatchLines(m.items[m.cursor])...)
		}
	}

	footer = m.footer().lines(w)
	// Keep the selected row on screen when the list is taller than the
	// window, so Enter never acts on a row the user cannot see.
	room := max(m.height, 1) - len(footer) - (len(lines) - (listEnd - listStart))
	list, first := scrollWindowAt(lines[listStart:listEnd], cursorLine-listStart, room)
	itemAt = map[int]int{}
	for r := range list {
		cut := hasMoreLine(len(list), r, first, listEnd-listStart)
		if it := listItem[first+r]; it >= 0 && !cut {
			itemAt[listStart+r] = it
		}
	}
	lines = append(append(append([]string(nil), lines[:listStart]...), list...), lines[listEnd:]...)
	return lines, footer, itemAt
}

// scrollWindow returns at most room of rows, keeping row cursor in view,
// with a dim line where rows are cut off above or below.
func scrollWindow(rows []string, cursor, room int) []string {
	out, _ := scrollWindowAt(rows, cursor, room)
	return out
}

// hasMoreLine reports whether row r of a window of shown rows, starting at
// first of total, is a "more" line instead of a row: scrollWindowAt draws
// them only with room for three or more rows, so a one- or two-row window
// shows real rows at its edges, and they can be tapped.
func hasMoreLine(shown, r, first, total int) bool {
	if shown < 3 {
		return false
	}
	return (r == 0 && first > 0) || (r == shown-1 && first+shown < total)
}

// scrollWindowAt is scrollWindow that also returns the index of the first
// row shown.
func scrollWindowAt(rows []string, cursor, room int) ([]string, int) {
	if len(rows) <= room || room < 1 {
		return rows, 0
	}
	if room < 3 {
		// No room for the "more" lines: still keep the selected row shown.
		first := min(max(cursor-room+1, 0), len(rows)-room)
		return append([]string(nil), rows[first:first+room]...), first
	}
	first := 0
	if cursor > room/2 {
		first = cursor - room/2
	}
	first = min(first, len(rows)-room)
	out := append([]string(nil), rows[first:first+room]...)
	if first > 0 {
		out[0] = dimStyle.Render(fmt.Sprintf("↑ %d more", first+1))
	}
	if below := len(rows) - (first + room); below > 0 {
		out[len(out)-1] = dimStyle.Render(fmt.Sprintf("↓ %d more", below+1))
	}
	return out, first
}

func (m model) itemLine(it item, selected bool, width int) string {
	pointer := "  "
	if selected {
		pointer = cursorStyle.Render("› ")
	}
	label, size, short := "", "", ""
	switch it.kind {
	case itemLocal:
		label, size, short = filepath.Base(it.path), humanSize(it.size), dimStyle.Render(familyLabel(it.family))
	case itemCatalog:
		label, size = "⬇ "+it.cat.Name, humanSize(it.cat.Size)
		if fits, known := m.fits(it.cat); known && fits {
			short = okStyle.Render("✓ fits")
		} else if known {
			short = warnStyle.Render("too big for this GPU")
		}
	case itemUpscaler:
		label, size, short = strings.TrimSuffix(filepath.Base(it.path), filepath.Ext(it.path)), humanSize(it.size), dimStyle.Render("installed")
	case itemUpscalerCatalog, itemLoRACatalog:
		label, size = "⬇ "+it.cat.Name, humanSize(it.cat.Size)
	case itemLoRA:
		label, size, short = strings.TrimSuffix(filepath.Base(it.path), filepath.Ext(it.path)), humanSize(it.size), dimStyle.Render("for "+familyLabel(it.family))
	case itemLink:
		label = "⬇ Paste a link…"
	case itemGet:
		label = "⬇ Get models, LoRAs and upscalers…"
	case itemPath:
		label = "Open a model file…"
	case itemFake:
		label = "Fake engine"
	}
	// The name gets most of the width; the selected row's longer note is on
	// a line of its own under the list (itemDetail).
	nameWidth := min(40, max(width-30, 16))
	if selected {
		label = cursorStyle.Render(fmt.Sprintf("%-*s", nameWidth, label))
	} else {
		label = fmt.Sprintf("%-*s", nameWidth, label)
	}
	return fit(fmt.Sprintf("%s%s %8s  %s", pointer, label, size, short), width)
}

// itemDetail is the note on the selected row, shown under the list: where a
// model is, what a download is for, or what an entry does.
func (m model) itemDetail(it item) string {
	switch it.kind {
	case itemLocal:
		if !it.ready {
			return "needs sd-server · " + it.path
		}
		return it.path
	case itemCatalog, itemUpscalerCatalog, itemLoRACatalog:
		return it.cat.Note
	case itemUpscaler:
		return "clients choose it when they upscale · " + it.path
	case itemLoRA:
		return "turn on with w · " + it.path
	case itemLink:
		return "Hugging Face, Civitai or a direct link"
	case itemGet:
		return "models, LoRAs and upscalers to download, and the installed upscalers and LoRAs"
	case itemPath:
		return "type or drag in the path of a model file"
	case itemFake:
		return "test images, no model needed"
	}
	return ""
}

func (m model) downloadLines(width int) []string {
	d := m.dl
	lines := []string{boldStyle.Render("Downloading ") + d.name}
	speed := ""
	if rate, ok := d.speed.rate(time.Now()); ok {
		speed = "  " + humanSize(int64(rate)) + "/s"
	}
	if d.total > 0 {
		pct := int(d.done * 100 / d.total)
		barWidth := min(40, max(width-40, 10))
		lines = append(lines, fmt.Sprintf("%s %3d%%  %s / %s%s", okStyle.Render(bar(int(d.done/1024), int(d.total/1024), barWidth)), pct, humanSize(d.done), humanSize(d.total), speed))
	} else {
		lines = append(lines, humanSize(d.done)+speed)
	}
	if d.status != "" {
		lines = append(lines, warnStyle.Render(d.status))
	}
	return lines
}

// --- Dashboard -----------------------------------------------------------------

// runState is the state the dashboard shows.
func (m model) runState() (snapshot, Status) {
	st := m.status
	if st.GenPort == 0 {
		st = m.opt.Backend.Status()
	}
	return m.opt.State.snapshot(), st
}

// runTop is the dashboard's top: status, readings and warnings. It stays
// above the log and the failures and analysis views.
func (m model) runTop(s snapshot, st Status, fails []diag.Failure) []string {

	header := titleStyle.Render("dreambridge") + dimStyle.Render(" "+m.opt.Version) + "  " + m.engineBadge(s) +
		dimStyle.Render("  engine: ") + st.Engine + dimStyle.Render("  model: ") + st.Model + modelFamilySuffix(st)
	switch st.Mode {
	case ModeSafe, ModeCPU:
		header += "  " + okStyle.Render(st.Mode.Label())
	case ModeIGPU:
		label := st.Mode.Label()
		if st.IGPU != "" {
			label += " (" + st.IGPU + ")"
		}
		header += "  " + okStyle.Render(label)
	}
	var lines []string
	lines = append(lines, header)
	if l := m.statsLine(st); l != "" {
		lines = append(lines, l)
	}
	lines = append(lines, m.gpuLines()...)
	if l := loraSummary(m.opt.Backend.LoRAs()); l != "" {
		if why := loraInactive(st); why != "" {
			lines = append(lines, boldStyle.Render("LoRAs ")+warnStyle.Render(l+" (not applied: "+why+")"))
		} else {
			lines = append(lines, boldStyle.Render("LoRAs ")+loraStatusLine(m.opt.Backend.LoRAs(), st))
		}
	}
	if w := m.batteryWarning(st); w != "" {
		lines = append(lines, w)
	}
	if m.startErr != "" {
		lines = append(lines, errStyle.Render("Failed to start: "+m.startErr))
	} else if s.healthKnown && s.healthErr != nil && !m.starting {
		lines = append(lines, warnStyle.Render("Not ready: "+s.healthErr.Error()))
	}
	if len(fails) > 0 && !m.showFails {
		f := fails[len(fails)-1]
		lines = append(lines, errStyle.Render(fmt.Sprintf("⚠ %s %s: %s", f.Time.Format("15:04:05"), f.Kind, f.Error))+dimStyle.Render("  (f: details)"))
		if f.Hint != "" {
			lines = append(lines, warnStyle.Render("  → "+f.Hint))
		}
	}
	if top := m.topFinding(); top != "" && !m.showFails && !m.showAnalysis {
		lines = append(lines, top)
	}
	return lines
}

// scrollMax is how far a scrolled view of body can scroll below runTop.
func (m model) scrollMax(body []string) int {
	s, st := m.runState()
	top := m.runTop(s, st, m.opt.Backend.Failures())
	room := max(m.height-len(top)-len(m.runFooter(m.width)), 1)
	return max(len(body)-room, 0)
}

func (m model) viewRun() string {
	w := m.width
	s, st := m.runState()
	fails := m.opt.Backend.Failures()
	lines := m.runTop(s, st, fails)
	if m.showAnalysis {
		footer := m.runFooter(w)
		body := m.analysisLines(w)
		room := max(m.height-len(lines)-len(footer), 1)
		off := min(m.anaScroll, max(len(body)-room, 0))
		body = body[off:]
		if len(body) > room {
			body = append(body[:room-1], warnStyle.Render(fmt.Sprintf("  ↓ %d more lines (↓ PgDn End)", len(body)-room+1)))
		}
		if off > 0 && len(body) > 0 {
			body[0] = warnStyle.Render(fmt.Sprintf("  ↑ %d lines above (↑ PgUp Home)", off))
		}
		return m.frame(append(lines, body...), footer...)
	}
	if m.showFails {
		footer := m.runFooter(w)
		body := m.failureLines(fails, w)
		room := max(m.height-len(lines)-len(footer), 1)
		maxScroll := max(len(body)-room, 0)
		off := min(m.failScroll, maxScroll)
		body = body[off:]
		if len(body) > room {
			body = append(body[:room-1], warnStyle.Render(fmt.Sprintf("  ↓ %d more lines (↓ PgDn End)", len(body)-room+1)))
		}
		if off > 0 && len(body) > 0 {
			body[0] = warnStyle.Render(fmt.Sprintf("  ↑ %d lines above (↑ PgUp Home)", off))
		}
		return m.frame(append(lines, body...), footer...)
	}

	if !m.logFull {
		lines = append(lines, rule(w), boldStyle.Render("Connect a client to:"))
		ports := fmt.Sprintf("generation :%d", st.GenPort)
		if st.ControlPort != 0 {
			ports = fmt.Sprintf("control :%d   ", st.ControlPort) + ports
		}
		hosts := st.Hosts
		if len(hosts) == 0 { // older backends: LAN addresses plus localhost
			hosts = append(append([]string(nil), st.Addrs...), "localhost")
			if st.LocalOnly {
				hosts = []string{"localhost"}
			}
		}
		for _, h := range hosts {
			lines = append(lines, "  "+addrStyle.Render(fmt.Sprintf("%-15s", h))+" "+ports)
		}
		if len(st.Listening) > 0 {
			lines = append(lines, dimStyle.Render("  listening on "+strings.Join(st.Listening, ", ")))
		}
		switch {
		case st.LocalOnly:
			lines = append(lines, warnStyle.Render("  Local only (-local-only): other devices cannot connect."))
		case len(s.clients) == 0:
			lines = append(lines, dimStyle.Render("  No other device has connected yet. If one cannot, check the IP above and allow dreambridge in the firewall."))
		default:
			var seen []string
			for _, c := range s.clients[:min(len(s.clients), 3)] {
				var parts []string
				if !c.control.IsZero() {
					parts = append(parts, "control "+c.control.Format("15:04:05"))
				}
				if !c.generation.IsZero() {
					parts = append(parts, "generation "+c.generation.Format("15:04:05"))
				}
				seen = append(seen, c.ip+" ("+strings.Join(parts, ", ")+")")
			}
			lines = append(lines, okStyle.Render("  Connected devices: ")+strings.Join(seen, "; "))
		}
		if s.selected != "" {
			l := dimStyle.Render("Client selected: ") + s.selected + dimStyle.Render("  at "+s.selectedAt.Format("15:04:05"))
			if s.selectedErr != "" {
				l += errStyle.Render("  " + s.selectedErr)
			}
			lines = append(lines, l)
		}
		lines = append(lines, rule(w))
		lines = append(lines, m.generationLines(s)...)
		lines = append(lines, rule(w), boldStyle.Render("Requests"))
		reqs := lastN(s.requests, 5)
		if len(reqs) == 0 {
			lines = append(lines, dimStyle.Render("  none yet"))
		}
		for _, r := range reqs {
			lines = append(lines, "  "+r)
		}
	}

	// The log fills the rest of the screen.
	footer := m.runFooter(w)
	lines = append(lines, rule(w))
	logTitle := boldStyle.Render("Log")
	if st.LogPath != "" {
		logTitle += dimStyle.Render("  full log: " + st.LogPath)
	}
	lines = append(lines, logTitle)
	room := m.height - len(lines) - len(footer)
	if room > 0 {
		lines = append(lines, m.logWindow(s.logs, room)...)
	}
	return m.frame(lines, footer...)
}

// statsLine shows CPU and memory of the system and of sd-server.
func (m model) statsLine(st Status) string {
	if m.stats == nil {
		if m.statsErr != "" {
			return dimStyle.Render("CPU and memory: " + m.statsErr)
		}
		return ""
	}
	s := m.stats
	memPct := 0.0
	if s.MemTotal > 0 {
		memPct = float64(s.MemUsed) / float64(s.MemTotal) * 100
	}
	line := boldStyle.Render("CPU ") + gauge(s.CPU, 10) + fmt.Sprintf(" %3.0f%%", s.CPU) +
		boldStyle.Render("   Memory ") + gauge(memPct, 10) + fmt.Sprintf(" %s / %s", gb(s.MemUsed), gb(s.MemTotal))
	if s.ProcOK {
		line += boldStyle.Render("   sd-server ") + fmt.Sprintf("%s · %.0f%% CPU", gb(s.ProcRSS), s.ProcCPU)
	} else if st.PID == 0 && st.Engine == "sd-server" {
		line += dimStyle.Render("   sd-server: external, not measured")
	}
	if p := m.power; p.Known {
		label := "AC"
		if p.OnBattery {
			label = "battery"
		}
		if p.Percent >= 0 {
			label += fmt.Sprintf(" %d%%", p.Percent)
		}
		if p.OnBattery {
			line += boldStyle.Render("   Power ") + warnStyle.Render(label)
		} else {
			line += boldStyle.Render("   Power ") + label
		}
	}
	return line
}

// gpuLine shows each GPU's load, memory, temperature and power, as far as
// the system reports them. The first GPU gets the full detail.
// gpuLines shows each GPU on its own line, so a narrow terminal cuts off
// neither: the integrated GPU's load shows whether its mode works.
func (m model) gpuLines() []string {
	var lines []string
	for _, g := range m.gpus {
		if !g.Known() {
			continue
		}
		p := g.Name
		if g.Busy >= 0 {
			p += " " + gauge(g.Busy, 10) + fmt.Sprintf(" %.0f%%", g.Busy)
		}
		if g.MemUsed > 0 && g.MemTotal > 0 {
			mem := fmt.Sprintf(" · %s/%s", gb(g.MemUsed), gb(g.MemTotal))
			if float64(g.MemUsed) >= 0.9*float64(g.MemTotal) {
				mem = warnStyle.Render(mem)
			}
			p += mem
		} else if g.MemUsed > 0 {
			p += " · " + gb(g.MemUsed)
		}
		if g.TempC >= 0 {
			t := fmt.Sprintf(" · %.0f °C", g.TempC)
			switch {
			case g.TempC >= 85:
				t = errStyle.Render(t)
			case g.TempC >= 75:
				t = warnStyle.Render(t)
			}
			p += t
		}
		if g.PowerW >= 0 {
			p += fmt.Sprintf(" · %.0f W", g.PowerW)
		}
		label := "     "
		if len(lines) == 0 {
			label = "GPU  "
		}
		lines = append(lines, boldStyle.Render(label)+p)
	}
	return lines
}

// batteryWarning is shown while a real model runs on battery power.
func (m model) batteryWarning(st Status) string {
	if !m.power.Known || !m.power.OnBattery || st.Engine != "sd-server" {
		return ""
	}
	return warnStyle.Render("⚠ On battery: plug in the charger. A GPU at full load can draw more power than the battery gives, which can crash the computer.")
}

// gauge is a bar colored by how full it is.
func gauge(pct float64, width int) string {
	style := okStyle
	switch {
	case pct >= 85:
		style = errStyle
	case pct >= 60:
		style = warnStyle
	}
	return style.Render(bar(int(pct), 100, width))
}

func gb(n uint64) string { return fmt.Sprintf("%.1f GB", float64(n)/(1<<30)) }

func (m model) engineBadge(s snapshot) string {
	switch {
	case m.startErr != "":
		return errStyle.Render("● failed")
	case m.starting:
		return warnStyle.Render("● starting")
	case !s.healthKnown:
		return warnStyle.Render("● checking")
	case s.healthErr != nil:
		return errStyle.Render("● not ready")
	case s.busy:
		return addrStyle.Render("● generating")
	default:
		return okStyle.Render("● ready")
	}
}

func (m model) generationLines(s snapshot) []string {
	var lines []string
	if s.busy {
		lines = append(lines,
			boldStyle.Render("Now   ")+fmt.Sprintf("%dx%d  ", s.width, s.height)+okStyle.Render(bar(s.step, s.total, 20))+
				fmt.Sprintf(" %d/%d  %s", s.step, s.total, roundDur(s.now.Sub(s.jobStart))),
			"      "+dimStyle.Render(quote(s.prompt)))
	} else {
		lines = append(lines, boldStyle.Render("Now   ")+dimStyle.Render("idle, waiting for requests"))
	}
	switch {
	case s.lastDone.IsZero():
		lines = append(lines, boldStyle.Render("Last  ")+dimStyle.Render("-"))
	case s.lastErr != "":
		lines = append(lines, boldStyle.Render("Last  ")+errStyle.Render("failed: "+s.lastErr))
	default:
		l := boldStyle.Render("Last  ") + fmt.Sprintf("%s, %d steps, %s", s.lastSize, s.lastSteps, roundDur(s.lastTook))
		t := s.lastTiming
		detail := fmt.Sprintf("queue %s, engine %s, progress %s, encode %s, send %s",
			roundDur(t.Queue), roundDur(t.Engine), roundDur(t.Progress), roundDur(t.Encode), roundDur(t.Send))
		if s.lastFirstMs > 0 {
			detail = fmt.Sprintf("first step %dms; ", s.lastFirstMs) + detail
		}
		lines = append(lines, l+dimStyle.Render("  ("+detail+")"))
	}
	lines = append(lines, boldStyle.Render("Total ")+fmt.Sprintf("%d done, %d failed", s.done, s.failed))
	if s.warning != "" {
		lines = append(lines, boldStyle.Render("Note  ")+warnStyle.Render(s.warningAt.Format("15:04:05")+" "+s.warning))
	}
	if m.notice != "" {
		style := okStyle
		if m.noticeErr {
			style = errStyle
		}
		if m.testing {
			style = warnStyle
		}
		lines = append(lines, boldStyle.Render("Test  ")+style.Render(m.notice))
	}
	return lines
}

func (m model) logWindow(logs []string, room int) []string {
	end := len(logs) - min(m.logScroll, max(len(logs)-room, 0))
	start := max(end-room, 0)
	var out []string
	for _, l := range logs[start:end] {
		out = append(out, dimStyle.Render("  "+l))
	}
	if m.logScroll > 0 && len(out) > 0 {
		out[len(out)-1] = warnStyle.Render(fmt.Sprintf("  ↓ scrolled up %d lines, press End to follow", len(logs)-end))
	}
	return out
}

// failureLines lists failures newest first, with their hint and output.
func (m model) failureLines(fails []diag.Failure, w int) []string {
	lines := []string{rule(w), boldStyle.Render("Failures") + dimStyle.Render(" (newest first)")}
	if len(fails) == 0 {
		return append(lines, dimStyle.Render("  none"))
	}
	for i := len(fails) - 1; i >= 0; i-- {
		f := fails[i]
		lines = append(lines, "", errStyle.Render(fmt.Sprintf("%s  %s: %s", f.Time.Format("15:04:05"), f.Kind, f.Error)))
		if f.Model != "" {
			lines = append(lines, dimStyle.Render("  model: ")+f.Model)
		}
		if f.Hint != "" {
			lines = append(lines, warnStyle.Render("  likely cause: "+f.Hint))
		}
		if len(f.Output) > 0 {
			lines = append(lines, dimStyle.Render("  last sd-server output:"))
			for _, l := range lastN(f.Output, 12) {
				lines = append(lines, dimStyle.Render("    "+l))
			}
		}
	}
	return lines
}

func (m model) runFooter(w int) []string { return m.footer().lines(w) }

// viewModeMenu lets the user pick the GPU mode.
func (m model) viewModeMenu() string {
	st := m.opt.Backend.Status()
	where := "for the next model you start"
	if m.screen == screenRun && st.Engine == "sd-server" && st.PID != 0 {
		where = "the running model restarts with it"
	}
	lines := []string{
		titleStyle.Render("dreambridge") + "  " + boldStyle.Render("Choose the GPU mode") + dimStyle.Render("  ("+where+")"),
		"",
	}
	for i, mode := range AllModes {
		label, note := mode.Label(), mode.Explain()
		if mode == ModeIGPU && st.IGPU != "" {
			note = st.IGPU + ": " + note
		}
		available := m.modeAvailable(mode)
		switch {
		case !available && st.IGPUPending:
			note = "looking for an integrated GPU…"
		case !available:
			note = "not available on this computer (no integrated GPU found)"
		}
		mark := ""
		if mode == st.ModeNext {
			mark = okStyle.Render("  ✓ selected")
		}
		if m.screen == screenRun && mode == st.Mode && st.Engine == "sd-server" {
			mark += dimStyle.Render("  (in use)")
		}
		row := fmt.Sprintf("%-16s %s", label, note)
		switch {
		case i == m.modeCursor:
			lines = append(lines, cursorStyle.Render("› "+row)+mark)
		case !available:
			lines = append(lines, dimStyle.Render("  "+row))
		default:
			lines = append(lines, "  "+fmt.Sprintf("%-16s ", label)+dimStyle.Render(note)+mark)
		}
	}
	lines = append(lines, "",
		dimStyle.Render("If the computer crashes or restarts while generating, try safe mode, then the integrated GPU,"),
		dimStyle.Render("then CPU only. CPU only never uses the GPU."))
	return m.frame(lines, m.footer().lines(m.width)...)
}

// topFinding is the most serious finding of the log analysis, as one
// dashboard line, or "".
func (m model) topFinding() string {
	fs := m.analysis.Findings
	if len(fs) == 0 || fs[0].Severity < diag.SevWarn {
		return ""
	}
	style := warnStyle
	if fs[0].Severity == diag.SevProblem {
		style = errStyle
	}
	more := ""
	if len(fs) > 1 {
		more = fmt.Sprintf(" (+%d more)", len(fs)-1)
	}
	return style.Render("⚠ Analysis: "+fs[0].Text) + dimStyle.Render(more+"  (a: details)")
}

// analysisLines is the analysis view: live warnings, findings from the logs
// with what to do, and the recent runs.
func (m model) analysisLines(w int) []string {
	lines := []string{rule(w), boldStyle.Render("Analysis") + dimStyle.Render(" (refreshed when opened)"), ""}
	section := func(title string, fs []diag.Finding) {
		lines = append(lines, boldStyle.Render(title))
		if len(fs) == 0 {
			lines = append(lines, dimStyle.Render("  nothing suspicious"))
		}
		for _, f := range fs {
			style := warnStyle
			if f.Severity == diag.SevProblem {
				style = errStyle
			}
			lines = append(lines, wrapStyled(style, "  • ", "    ", f.Text, w)...)
			if f.Hint != "" {
				lines = append(lines, wrapStyled(dimStyle, "    → ", "      ", f.Hint, w)...)
			}
		}
		lines = append(lines, "")
	}
	section("Now", m.liveFindings())
	section("From the logs of the last runs", m.analysis.Findings)
	lines = append(lines, boldStyle.Render("Recent runs")+dimStyle.Render(" (newest first)"))
	if len(m.analysis.Runs) == 0 {
		lines = append(lines, dimStyle.Render("  no logs yet"))
	}
	for _, r := range m.analysis.Runs {
		style := okStyle
		switch {
		case r.Current:
			style = dimStyle
		case !r.EndKnown:
			style = dimStyle
		case !r.Clean:
			style = errStyle
		}
		lines = append(lines, wrapStyled(style, "  ", "    ", r.Line(), w)...)
		if r.LastMonitor != "" && !r.Clean && !r.Current && r.EndKnown {
			lines = append(lines, wrapStyled(dimStyle, "    last readings: ", "      ", r.LastMonitor, w)...)
		}
		for _, e := range r.Events {
			style := warnStyle
			if e.Fatal() {
				style = errStyle
			}
			lines = append(lines, wrapStyled(style, "    Windows: ", "      ", e.Line(), w)...)
		}
	}
	if title, evs := m.analysis.EventLines(); title != "" {
		lines = append(lines, "", boldStyle.Render(title))
		for _, l := range evs {
			lines = append(lines, wrapStyled(dimStyle, "  ", "    ", l, w)...)
		}
	}
	return lines
}

// wrapStyled wraps text to width w: the first line starts with first, the
// others with rest. The dashboard cuts long lines, and these must be read
// in full.
func wrapStyled(style lipgloss.Style, first, rest, text string, w int) []string {
	limit := max(w-max(ansi.StringWidth(first), ansi.StringWidth(rest)), 20)
	var out []string
	for i, l := range strings.Split(ansi.Wrap(text, limit, ""), "\n") {
		prefix := rest
		if i == 0 {
			prefix = first
		}
		out = append(out, style.Render(prefix+strings.TrimRight(l, " ")))
	}
	return out
}

// marksShown reports whether the catalog shows fit marks.
func (m model) marksShown() bool {
	for _, c := range Catalog {
		if _, known := m.fits(c); known {
			return true
		}
	}
	return false
}

// keepEnd shortens s to width cells by cutting its start, so a long path
// still shows its file name.
func keepEnd(s string, width int) string {
	r := []rune(s)
	if width <= 1 || len(r) <= width {
		return s
	}
	return "…" + string(r[len(r)-(width-1):])
}

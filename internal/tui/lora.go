package tui

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/olecve/dreambridge/internal/modelinfo"
)

// The LoRA menu (w): Local Dream's API has no LoRA field, so the LoRAs a
// generation uses are chosen here, with a weight each.

// loraMenu is the LoRA menu's state while it is open.
type loraMenu struct {
	files    []LoRAFile         // installed LoRAs, read when the menu opens
	families []modelinfo.Family // the family each is for
	dir      string             // their folder
	cursor   int
	warn     string // why the LoRA just turned on may not work
}

// loraWeightStep is how much ← and → change a weight.
const loraWeightStep = 0.1

func (m model) loraDirs() []string {
	dirs := append([]string(nil), m.opt.ModelDirs...)
	if m.opt.DownloadDir != "" {
		dirs = append(dirs, m.opt.DownloadDir)
	}
	return dirs
}

// openLoRAMenu reads the installed LoRAs and opens the menu.
func (m model) openLoRAMenu() model {
	// The running sd-server's folder, which may be the user's own
	// --lora-model-dir; else the one a model start would use.
	var dir string
	var files []LoRAFile
	if d := m.opt.Backend.Status().LoRADir; d != "" {
		dir, files = d, listLoRAs(d)
	} else {
		dir, files = FindLoRAs(m.loraDirs())
	}
	families := make([]modelinfo.Family, len(files))
	for i, f := range files {
		families[i] = loraFamilyOf(f.Path)
	}
	m.loras = &loraMenu{files: files, families: families, dir: dir}
	return m
}

// activeLoRA returns the weight of an active LoRA, and whether it is active.
func activeLoRA(active []LoRA, rel string) (float64, bool) {
	for _, l := range active {
		if l.Rel == rel {
			return l.Weight, true
		}
	}
	return 0, false
}

func (m model) loraMenuKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	lm := m.loras
	active := m.opt.Backend.LoRAs()
	set := func(rel string, weight float64, on bool) {
		var next []LoRA
		for _, l := range active {
			if l.Rel != rel {
				next = append(next, l)
			}
		}
		if on {
			next = append(next, LoRA{Rel: rel, Weight: weight})
		}
		m.opt.Backend.SetLoRAs(next)
	}
	switch msg.String() {
	case "esc", "w", "q", "enter":
		m.loras = nil
		return m, nil
	case "up", "k":
		if lm.cursor > 0 {
			lm.cursor--
		}
	case "down", "j", "tab":
		if lm.cursor < len(lm.files)-1 {
			lm.cursor++
		}
	case "space", "x":
		if len(lm.files) > 0 {
			rel := lm.files[lm.cursor].Rel
			w, on := activeLoRA(active, rel)
			if !on {
				w = 0.8 // a usual starting weight
			}
			set(rel, w, !on)
			lm.warn = ""
			if st := m.opt.Backend.Status(); !on {
				if _, fits := loraMatch(lm.families[lm.cursor], st); !fits {
					lm.warn = fmt.Sprintf("%s is for %s models, but %s is %s: it will fail or look wrong.",
						strings.TrimSuffix(filepath.Base(rel), filepath.Ext(rel)), lm.families[lm.cursor], st.Model, st.ModelFamily)
				}
			}
		}
	case "left", "h", "right", "l", "-", "+", "=":
		if len(lm.files) > 0 {
			rel := lm.files[lm.cursor].Rel
			w, on := activeLoRA(active, rel)
			if !on {
				return m, nil
			}
			step := loraWeightStep
			if s := msg.String(); s == "left" || s == "h" || s == "-" {
				step = -step
			}
			w = math.Round((w+step)*10) / 10
			set(rel, math.Max(-2, math.Min(2, w)), true)
		}
	}
	return m, nil
}

// loraMenuLayout draws the LoRA menu: its lines, and which LoRA each line
// shows (by line index), so a tap on a row can select it.
func (m model) loraMenuLayout() ([]string, map[int]int) {
	lm := m.loras
	active := m.opt.Backend.LoRAs()
	lines := []string{
		titleStyle.Render("dreambridge") + "  " + boldStyle.Render("LoRAs") + dimStyle.Render("  (applied to every generation, from the next one)"),
		"",
	}
	st := m.opt.Backend.Status()
	if m.screen == screenRun && loraInactive(st) != "" {
		lines = append(lines, warnStyle.Render("Not applied now: "+loraInactive(st)+". The choice is kept for a model you start."), "")
	}
	if st.Model != "" && st.ModelFamily != "" {
		lines = append(lines, dimStyle.Render("The model is ")+st.Model+dimStyle.Render(" ("+string(st.ModelFamily)+"):  ")+
			okStyle.Render("✓")+dimStyle.Render(" fits it,  ")+warnStyle.Render("⚠")+dimStyle.Render(" made for another family"), "")
	}
	if lm.warn != "" {
		lines = append(lines, warnStyle.Render("⚠ "+lm.warn), "")
	}
	if len(lm.files) == 0 {
		where := "a \"loras\" folder inside your models folder"
		if len(m.opt.ModelDirs) > 0 {
			where = filepath.Join(m.opt.ModelDirs[0], LoRAsDir)
		}
		lines = append(lines,
			"No LoRAs installed. Put LoRA files (.safetensors) in "+where+",",
			"or download one from the LoRAs group in the model picker.")
	}
	var rows []string
	for i, f := range lm.files {
		box, weight := "[ ]", ""
		if w, on := activeLoRA(active, f.Rel); on {
			box, weight = okStyle.Render("[x]"), fmt.Sprintf("weight %.1f", w)
		}
		// The mark and the columns come first and the name last, so a
		// narrow terminal cuts the name, never whether the LoRA fits.
		row := fmt.Sprintf("%s %s %-16s %-10s %8s  %s", box, loraMark(lm.families[i], st), "for "+familyLabel(lm.families[i]),
			weight, humanSize(f.Size), strings.TrimSuffix(f.Rel, filepath.Ext(f.Rel)))
		if i == lm.cursor {
			row = cursorStyle.Render("› ") + row
		} else {
			row = "  " + row
		}
		rows = append(rows, fit(row, m.width))
	}
	// Header, the three lines below and the key bar stay; the list scrolls.
	room := max(m.height, 1) - len(lines) - 3 - len(m.footer().lines(m.width))
	shown, first := scrollWindowAt(rows, lm.cursor, room)
	rowAt := map[int]int{}
	for r := range shown {
		cut := hasMoreLine(len(shown), r, first, len(rows))
		if !cut {
			rowAt[len(lines)+r] = first + r
		}
	}
	lines = append(lines, shown...)
	lines = append(lines, "",
		dimStyle.Render("A LoRA must match the model's family: SD 1.5 LoRAs for SD 1.5 models, SDXL LoRAs for SDXL."),
		dimStyle.Render("Many need a trigger word in the prompt; see the LoRA's page."))
	return lines, rowAt
}

// loraSummary describes the active LoRAs for the dashboard, or "".
func loraSummary(active []LoRA) string {
	if len(active) == 0 {
		return ""
	}
	parts := make([]string, len(active))
	for i, l := range active {
		parts[i] = fmt.Sprintf("%s %.1f", strings.TrimSuffix(filepath.Base(l.Rel), filepath.Ext(l.Rel)), l.Weight)
	}
	return strings.Join(parts, ", ")
}

// loraInactive says why chosen LoRAs are not applied now, or "" when they
// are: only an sd-server that dreambridge started gets them. They stay
// chosen for when one runs.
func loraInactive(st Status) string {
	switch {
	case st.LoRADir != "":
		return ""
	case st.Engine == "fake":
		return "the fake engine ignores LoRAs"
	case st.Engine == "sd-server" && st.PID == 0:
		return "an sd-server started outside dreambridge (-sd-url) gets no LoRAs"
	default:
		return "no model is running"
	}
}

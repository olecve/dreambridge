package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/olecve/dreambridge/internal/modelinfo"
)

// ModelFamilyOf is a model file's family: from its header, else from the
// catalog entry it was downloaded from.
func ModelFamilyOf(path string) modelinfo.Family { return modelFamilyOf(path) }

func modelFamilyOf(path string) modelinfo.Family {
	if f := modelinfo.ModelFamily(path); f != modelinfo.Unknown {
		return f
	}
	return catalogFamily(Catalog, path)
}

// LoRAFamilyOf is the family a LoRA file is for: from its header, else from
// the catalog entry it was downloaded from.
func LoRAFamilyOf(path string) modelinfo.Family { return loraFamilyOf(path) }

func loraFamilyOf(path string) modelinfo.Family {
	st, err := os.Stat(path)
	if err != nil {
		return catalogFamily(LoRACatalog, path)
	}
	// Each generation and redraw asks, so the header is read once per
	// version of the file.
	loraFamilies.mu.Lock()
	defer loraFamilies.mu.Unlock()
	// The same file (os.SameFile: a replaced file or a re-pointed link
	// is another one, even with the same size and time), unchanged.
	if c, ok := loraFamilies.byPath[path]; ok && os.SameFile(c.info, st) && c.info.Size() == st.Size() && c.info.ModTime().Equal(st.ModTime()) {
		return c.family
	}
	f := modelinfo.LoRAFamily(path)
	if f == modelinfo.Unknown {
		f = catalogFamily(LoRACatalog, path)
	}
	loraFamilies.byPath[path] = cachedFamily{st, f}
	return f
}

type cachedFamily struct {
	info   os.FileInfo
	family modelinfo.Family
}

var loraFamilies = struct {
	mu     sync.Mutex
	byPath map[string]cachedFamily
}{byPath: map[string]cachedFamily{}}

func catalogFamily(list []CatalogModel, path string) modelinfo.Family {
	for _, c := range list {
		if strings.EqualFold(c.File, filepath.Base(path)) {
			return c.Family
		}
	}
	return modelinfo.Unknown
}

// familyLabel shows a family, or that it is not known.
func familyLabel(f modelinfo.Family) string {
	if f == modelinfo.Unknown {
		return "type unknown"
	}
	return string(f)
}

// modelFamilySuffix shows the running model's family after its name, like
// " (SDXL)", or nothing when it is not known.
func modelFamilySuffix(st Status) string {
	if st.ModelFamily == modelinfo.Unknown || st.Model == "" {
		return ""
	}
	return dimStyle.Render(" (" + string(st.ModelFamily) + ")")
}

// loraMatch says how a LoRA of family lora goes with the running model:
// "✓" when it fits, a warning when it does not, "" when not known.
func loraMatch(lora modelinfo.Family, st Status) (mark string, ok bool) {
	fits, known := modelinfo.Fits(lora, st.ModelFamily)
	switch {
	case !known:
		return "", true
	case fits:
		return okStyle.Render("✓ fits " + string(st.ModelFamily)), true
	default:
		return warnStyle.Render("⚠ the model is " + string(st.ModelFamily)), false
	}
}

// loraMark is a one-cell mark for the LoRA menu: ✓ when a LoRA of family
// lora fits the running model, ⚠ when it does not, a space when unknown.
func loraMark(lora modelinfo.Family, st Status) string {
	fits, known := modelinfo.Fits(lora, st.ModelFamily)
	switch {
	case !known:
		return " "
	case fits:
		return okStyle.Render("✓")
	default:
		return warnStyle.Render("⚠")
	}
}

// loraStatusLine lists the active LoRAs on the dashboard: those applied
// with their weight (and ✓ when they are known to fit the model), and
// those left out because they are for another family, with a warning.
//
// It says "not applied" exactly where the bridge leaves a LoRA out: a
// missing file, or firm evidence (header or catalog) that the families
// differ. A mismatch seen only from a name is a "may not fit".
func loraStatusLine(active []LoRA, st Status) string {
	parts := make([]string, len(active))
	for i, l := range active {
		name := strings.TrimSuffix(filepath.Base(l.Rel), filepath.Ext(l.Rel))
		path := filepath.Join(st.LoRADir, filepath.FromSlash(l.Rel))
		if info, err := os.Stat(path); st.LoRADir != "" && (err != nil || !info.Mode().IsRegular()) {
			parts[i] = warnStyle.Render(fmt.Sprintf("⚠ %s (file missing: not applied)", name))
			continue
		}
		family, sure := modelinfo.Unknown, modelinfo.Unknown
		if st.LoRADir != "" {
			family, sure = loraFamilyOf(path), LoRAFamilySure(path)
		}
		if fits, known := modelinfo.Fits(sure, st.ModelFamilySure); known && !fits {
			parts[i] = warnStyle.Render(fmt.Sprintf("⚠ %s (for %s: not applied to this %s model)", name, sure, st.ModelFamilySure))
			continue
		}
		// What sd-server reported when it last applied this LoRA, if it has.
		if res, ok := st.LoRAResults[l.Rel]; ok && res.Total > 0 {
			switch {
			case res.Applied == 0:
				parts[i] = warnStyle.Render(fmt.Sprintf("⚠ %s %.1f (sd-server applied none of its %d parts: it has no effect)", name, l.Weight, res.Total))
			case res.Skipped > 0:
				parts[i] = warnStyle.Render(fmt.Sprintf("⚠ %s %.1f (sd-server skipped %d of %d parts: likely for another model family)", name, l.Weight, res.Skipped, res.Total))
			case res.Applied < res.Total:
				parts[i] = warnStyle.Render(fmt.Sprintf("⚠ %s %.1f (sd-server applied only %d of %d parts)", name, l.Weight, res.Applied, res.Total))
			default:
				parts[i] = okStyle.Render(fmt.Sprintf("%s %.1f ✓ applied %d/%d", name, l.Weight, res.Applied, res.Total))
			}
			continue
		}
		fits, known := modelinfo.Fits(family, st.ModelFamily)
		switch {
		case known && !fits:
			parts[i] = warnStyle.Render(fmt.Sprintf("⚠ %s %.1f (may be for %s; the model may be %s)", name, l.Weight, family, st.ModelFamily))
		case known:
			parts[i] = okStyle.Render(fmt.Sprintf("%s %.1f ✓", name, l.Weight))
		default:
			parts[i] = okStyle.Render(fmt.Sprintf("%s %.1f", name, l.Weight))
		}
	}
	return strings.Join(parts, dimStyle.Render(", "))
}

// loraMismatchLines warn, before a model starts, about active LoRAs known
// to be for another family than the selected model's: they would not be
// applied with it.
func (m model) loraMismatchLines(it item) []string {
	var family modelinfo.Family
	switch it.kind {
	case itemLocal:
		family = it.family
	case itemCatalog:
		family = it.cat.Family
	default:
		return nil
	}
	active := m.opt.Backend.LoRAs()
	if family == modelinfo.Unknown || len(active) == 0 {
		return nil
	}
	// Only the folder is needed: listing it on every redraw is slow for a
	// large or networked library.
	dir := m.status.LoRADir
	if dir == "" {
		dir = loraFolder(m.loraDirs())
	}
	// "Will not be applied" only on firm evidence for both, as the bridge
	// decides; a mismatch seen from a name "may not fit".
	sureModel := modelinfo.Unknown
	switch it.kind {
	case itemLocal:
		sureModel = ModelFamilySure(it.path)
	case itemCatalog:
		sureModel = it.cat.Family
	}
	var names []string
	allSure := true
	for _, l := range active {
		path := filepath.Join(dir, filepath.FromSlash(l.Rel))
		lora := modelinfo.Unknown
		if dir != "" {
			lora = loraFamilyOf(path)
		}
		if fits, known := modelinfo.Fits(lora, family); known && !fits {
			names = append(names, strings.TrimSuffix(filepath.Base(l.Rel), filepath.Ext(l.Rel))+" ("+string(lora)+")")
			if f, k := modelinfo.Fits(LoRAFamilySure(path), sureModel); !k || f {
				allSure = false
			}
		}
	}
	effect := "will not be applied"
	if !allSure {
		effect = "may not work with it"
	}
	// One line however many, so the warnings never push the selected model
	// off a short screen.
	switch len(names) {
	case 0:
		return nil
	case 1:
		return []string{warnStyle.Render(fmt.Sprintf("⚠ The active LoRA %s does not fit this %s model and %s. Change LoRAs with w.", names[0], family, effect))}
	}
	return []string{warnStyle.Render(fmt.Sprintf("⚠ %d active LoRAs do not fit this %s model and %s: %s. Change LoRAs with w.", len(names), family, effect, strings.Join(names, ", ")))}
}

// ModelFamilySure is a model's family when there is evidence enough to act
// on: its header or the catalog entry it came from, not its name.
func ModelFamilySure(path string) modelinfo.Family {
	if f := modelinfo.ModelFamilyFromHeader(path); f != modelinfo.Unknown {
		return f
	}
	return catalogFamily(Catalog, path)
}

// LoRAFamilySure is the family a LoRA is for, from its header or catalog
// entry, not its name; Unknown otherwise, or when the file is gone.
func LoRAFamilySure(path string) modelinfo.Family {
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
		return modelinfo.Unknown
	}
	if f := modelinfo.LoRAFamilyFromHeader(path); f != modelinfo.Unknown {
		return f
	}
	return catalogFamily(LoRACatalog, path)
}

// mismatchWarning says what happens to a LoRA just turned on that does not
// fit the running model, as the bridge will do it: left out on firm
// evidence (header or catalog), sent but likely ineffective on a guess.
// It is "" when the LoRA fits or the families are not known.
func mismatchWarning(rel, dir string, family modelinfo.Family, st Status) string {
	name := strings.TrimSuffix(filepath.Base(rel), filepath.Ext(rel))
	if fits, known := modelinfo.Fits(LoRAFamilySure(filepath.Join(dir, filepath.FromSlash(rel))), st.ModelFamilySure); known && !fits {
		return fmt.Sprintf("%s is for %s models, but %s is %s: it stays selected but is not applied to this model.", name, family, st.Model, st.ModelFamilySure)
	}
	if fits, known := modelinfo.Fits(family, st.ModelFamily); known && !fits {
		return fmt.Sprintf("%s seems to be for %s models and %s seems to be %s: it may have no effect.", name, family, st.Model, st.ModelFamily)
	}
	return ""
}

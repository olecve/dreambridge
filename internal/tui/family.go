package tui

import (
	"path/filepath"
	"strings"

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
	if f := modelinfo.LoRAFamily(path); f != modelinfo.Unknown {
		return f
	}
	return catalogFamily(LoRACatalog, path)
}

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

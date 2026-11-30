package tui

import (
	"path/filepath"
	"strings"

	"github.com/olecve/dreambridge/internal/modelinfo"
)

// modelFamilyOf is a model file's family: from its header, else from the
// catalog entry it was downloaded from.
func modelFamilyOf(path string) modelinfo.Family {
	if f := modelinfo.ModelFamily(path); f != modelinfo.Unknown {
		return f
	}
	return catalogFamily(Catalog, path)
}

// loraFamilyOf is the family a LoRA file is for: from its header, else from
// the catalog entry it was downloaded from.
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

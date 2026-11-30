package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	dl "github.com/olecve/dreambridge/internal/download"
)

// ModelFile is a model found on disk.
type ModelFile struct {
	Path string
	Size int64
}

var modelExts = map[string]bool{".gguf": true, ".safetensors": true, ".ckpt": true}

// UpscalersDir is the folder inside a models folder that holds upscaler
// (ESRGAN) models. They are not diffusion models, so the picker skips it.
const UpscalersDir = "upscalers"

// LoRAsDir is the folder inside a models folder that holds LoRAs, small
// add-ons that change a model's style. The picker does not list them as
// models.
const LoRAsDir = "loras"

// LoRAFile is a LoRA found on disk. Rel is its path inside the LoRA folder,
// with forward slashes, as sd-server names it.
type LoRAFile struct {
	Path string
	Rel  string
	Size int64
}

// FindLoRAs returns the LoRA folder, the "loras" folder of the first of
// dirs that has one (sd-server takes one --lora-model-dir), and the LoRA
// files in it and its subfolders, sorted by Rel.
func FindLoRAs(dirs []string) (string, []LoRAFile) {
	if dir := loraFolder(dirs); dir != "" {
		return dir, listLoRAs(dir)
	}
	return "", nil
}

// loraFolder returns the "loras" folder of the first of dirs that has one,
// without listing it.
func loraFolder(dirs []string) string {
	for _, d := range dirs {
		dir := filepath.Join(d, LoRAsDir)
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			continue
		}
		if abs, err := filepath.Abs(dir); err == nil {
			return abs
		}
	}
	return ""
}

// listLoRAs lists the LoRA files in dir and its subfolders, sorted by Rel.
func listLoRAs(abs string) []LoRAFile {
	// WalkDir does not follow a symlinked root, such as a loras folder
	// linked to a shared one; sd-server does, so resolve it first.
	root := abs
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		root = real
	}
	var out []LoRAFile
	filepath.WalkDir(root, func(path string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() || !dl.LoRAExts[strings.ToLower(filepath.Ext(path))] {
			return nil
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil // links are skipped: sd-server refuses ones that leave the folder
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		out = append(out, LoRAFile{Path: path, Rel: filepath.ToSlash(rel), Size: info.Size()})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Rel) < strings.ToLower(out[j].Rel) })
	return out
}

// FindUpscalers lists the upscaler files in the "upscalers" folder of each
// of dirs, sorted by name.
func FindUpscalers(dirs []string) []ModelFile {
	seen := map[string]bool{}
	var out []ModelFile
	for _, dir := range dirs {
		up := filepath.Join(dir, UpscalersDir)
		entries, err := os.ReadDir(up)
		if err != nil {
			continue
		}
		root, err := filepath.EvalSymlinks(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !dl.UpscalerExts[strings.ToLower(filepath.Ext(e.Name()))] {
				continue
			}
			abs, err := filepath.Abs(filepath.Join(up, e.Name()))
			if err != nil || seen[abs] {
				continue
			}
			// sd-server loads only files inside its --model-dir, the
			// models folder, and checks where a link really points.
			real, err := filepath.EvalSymlinks(abs)
			if err != nil || !inside(root, real) {
				continue
			}
			info, err := os.Stat(real)
			if err != nil || info.IsDir() {
				continue
			}
			seen[abs] = true
			out = append(out, ModelFile{Path: abs, Size: info.Size()})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(filepath.Base(out[i].Path)) < strings.ToLower(filepath.Base(out[j].Path))
	})
	return out
}

// FindModels lists model files directly inside dirs and one level below,
// sorted by name. Missing directories are skipped.
func FindModels(dirs []string) []ModelFile {
	seen := map[string]bool{}
	var out []ModelFile
	add := func(path string, size int64) {
		abs, err := filepath.Abs(path)
		if err != nil || seen[abs] {
			return
		}
		seen[abs] = true
		out = append(out, ModelFile{Path: abs, Size: size})
	}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			path := filepath.Join(dir, e.Name())
			if e.IsDir() && (strings.EqualFold(e.Name(), UpscalersDir) || strings.EqualFold(e.Name(), LoRAsDir)) {
				continue // upscalers and LoRAs, see FindUpscalers and FindLoRAs
			}
			if e.IsDir() {
				sub, err := os.ReadDir(path)
				if err != nil {
					continue
				}
				for _, s := range sub {
					if info, err := s.Info(); err == nil && !s.IsDir() && modelExts[strings.ToLower(filepath.Ext(s.Name()))] {
						add(filepath.Join(path, s.Name()), info.Size())
					}
				}
				continue
			}
			if info, err := e.Info(); err == nil && modelExts[strings.ToLower(filepath.Ext(e.Name()))] {
				add(path, info.Size())
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(filepath.Base(out[i].Path)) < strings.ToLower(filepath.Base(out[j].Path))
	})
	return out
}

// FindFile returns the first candidate path that exists as a regular file.
func FindFile(candidates []string) string {
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			if abs, err := filepath.Abs(c); err == nil {
				return abs
			}
			return c
		}
	}
	return ""
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<30:
		// Two decimals: a 6 GB download then moves in 10 MB steps, where one
		// decimal (100 MB steps) looked stuck.
		return fmt.Sprintf("%.2f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.0f MB", float64(n)/(1<<20))
	default:
		return fmt.Sprintf("%d KB", n/1024)
	}
}

// inside reports whether path is in dir or below it.
func inside(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

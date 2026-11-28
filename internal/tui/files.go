package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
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

var upscalerExts = map[string]bool{".pth": true, ".safetensors": true, ".gguf": true}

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
			if !upscalerExts[strings.ToLower(filepath.Ext(e.Name()))] {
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
			if e.IsDir() && strings.EqualFold(e.Name(), UpscalersDir) {
				continue // upscalers, see FindUpscalers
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
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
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

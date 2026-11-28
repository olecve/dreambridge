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

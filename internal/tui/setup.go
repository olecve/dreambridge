package tui

import (
	"bufio"
	"errors"
	"fmt"
	"io"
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

// Choice is the result of the setup menu.
type Choice struct {
	Fake      bool   // use the fake engine
	ModelPath string // model for sd-server, when not Fake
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

// ErrQuit is returned when the user quits the setup menu.
var ErrQuit = errors.New("setup cancelled")

// RunSetup shows the setup menu on out and reads the answer from in.
// sdServer is the sd-server binary found, or "" when none was found.
func RunSetup(in io.Reader, out io.Writer, sdServer string, models []ModelFile, modelDirs []string) (Choice, error) {
	r := bufio.NewReader(in)
	p := func(format string, a ...any) { fmt.Fprintf(out, format, a...) }

	p("\n%sdreambridge setup%s\n\n", bold, reset)
	if sdServer != "" {
		p("  sd-server: %s\n", sdServer)
	} else {
		p("  %ssd-server: not found.%s Only the fake engine is available.\n", yellow, reset)
		p("  Put the stable-diffusion.cpp files in a \"sdcpp\" folder next to dreambridge,\n")
		p("  or pass -sd-server-bin. See README.md.\n")
	}
	if len(modelDirs) > 0 {
		p("  Looked for models in: %s\n", strings.Join(modelDirs, ", "))
	}
	p("\n")

	def := "f"
	if sdServer != "" {
		for i, m := range models {
			p("  %s%2d)%s %-40s %8s  %s%s%s\n", cyan, i+1, reset, filepath.Base(m.Path), humanSize(m.Size), dim, filepath.Dir(m.Path), reset)
		}
		if len(models) == 0 {
			p("  %sNo model files found (.gguf, .safetensors, .ckpt).%s\n", dim, reset)
		} else {
			def = "1"
		}
	}
	p("  %s f)%s fake engine: test images, no model needed\n", cyan, reset)
	if sdServer != "" {
		p("  %s p)%s enter the path to a model file\n", cyan, reset)
	}
	p("  %s q)%s quit\n\n", cyan, reset)

	for {
		p("Choose [%s]: ", def)
		answer, err := readLine(r)
		if err != nil {
			return Choice{}, err
		}
		if answer == "" {
			answer = def
		}
		switch strings.ToLower(answer) {
		case "q":
			return Choice{}, ErrQuit
		case "f":
			return Choice{Fake: true}, nil
		case "p":
			if sdServer == "" {
				break
			}
			p("Model file: ")
			path, err := readLine(r)
			if err != nil {
				return Choice{}, err
			}
			// Terminals add quotes when a file is dragged in.
			path = strings.Trim(path, `"'`)
			if st, err := os.Stat(path); err != nil || st.IsDir() {
				p("%sNot a file: %s%s\n", red, path, reset)
				continue
			}
			abs, _ := filepath.Abs(path)
			return Choice{ModelPath: abs}, nil
		default:
			var n int
			if _, err := fmt.Sscanf(answer, "%d", &n); err == nil && sdServer != "" && n >= 1 && n <= len(models) {
				return Choice{ModelPath: models[n-1].Path}, nil
			}
		}
		p("%sPlease choose one of the options above.%s\n", red, reset)
	}
}

func readLine(r *bufio.Reader) (string, error) {
	s, err := r.ReadString('\n')
	if err != nil && (err != io.EOF || s == "") {
		if err == io.EOF {
			return "", ErrQuit
		}
		return "", err
	}
	return strings.TrimSpace(s), nil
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

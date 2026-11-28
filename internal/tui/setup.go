package tui

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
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

// DownloadFunc downloads rawURL into the models folder and returns the
// saved file's path. fileName may be empty; then the server or link names it.
type DownloadFunc func(ctx context.Context, rawURL, fileName string, progress func(done, total int64)) (string, error)

// SetupOptions configures the setup menu.
type SetupOptions struct {
	SDServer    string   // sd-server binary found, or ""
	ModelDirs   []string // folders searched for models
	DownloadDir string   // where downloads are saved; "" turns downloading off
	Download    DownloadFunc
}

// RunSetup shows the setup menu on out and reads the answers from in.
func RunSetup(in io.Reader, out io.Writer, opt SetupOptions) (Choice, error) {
	r := bufio.NewReader(in)
	p := func(format string, a ...any) { fmt.Fprintf(out, format, a...) }
	canDownload := opt.DownloadDir != "" && opt.Download != nil
	dirs := opt.ModelDirs
	if canDownload {
		dirs = append(append([]string(nil), dirs...), opt.DownloadDir)
	}

	p("\n%sdreambridge setup%s\n\n", bold, reset)
	if opt.SDServer != "" {
		p("  sd-server: %s\n", opt.SDServer)
	} else {
		p("  %ssd-server: not found.%s Only the fake engine is available.\n", yellow, reset)
		p("  Put the stable-diffusion.cpp files in a \"sdcpp\" folder next to dreambridge,\n")
		p("  or pass -sd-server-bin. See README.md.\n")
	}

	preferred := "" // model to select by default, set after a download
	for {
		models := FindModels(dirs)
		if len(dirs) > 0 {
			p("  Looked for models in: %s\n", strings.Join(dedupeStrings(dirs), ", "))
		}
		p("\n")
		def := "f"
		if opt.SDServer != "" {
			for i, m := range models {
				p("  %s%2d)%s %-40s %8s  %s%s%s\n", cyan, i+1, reset, filepath.Base(m.Path), humanSize(m.Size), dim, filepath.Dir(m.Path), reset)
				if m.Path == preferred || (preferred == "" && i == 0) {
					def = fmt.Sprint(i + 1)
				}
			}
			if len(models) == 0 {
				p("  %sNo model files found (.gguf, .safetensors, .ckpt).%s\n", dim, reset)
				if canDownload {
					def = "d"
				}
			}
		}
		p("  %s f)%s fake engine: test images, no model needed\n", cyan, reset)
		if opt.SDServer != "" {
			p("  %s p)%s enter the path to a model file\n", cyan, reset)
		}
		if canDownload {
			p("  %s d)%s download a model\n", cyan, reset)
		}
		p("  %s q)%s quit\n\n", cyan, reset)

		answer, err := ask(r, p, "Choose", def)
		if err != nil {
			return Choice{}, err
		}
		switch strings.ToLower(answer) {
		case "q":
			return Choice{}, ErrQuit
		case "f":
			return Choice{Fake: true}, nil
		case "d":
			if !canDownload {
				break
			}
			path, err := downloadMenu(r, p, opt)
			if err != nil {
				if errors.Is(err, ErrQuit) {
					return Choice{}, err
				}
				p("%s%v%s\n", red, err, reset)
			}
			if path != "" {
				preferred = path
			}
			continue
		case "p":
			if opt.SDServer == "" {
				break
			}
			path, err := ask(r, p, "Model file", "")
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
			if _, err := fmt.Sscanf(answer, "%d", &n); err == nil && opt.SDServer != "" && n >= 1 && n <= len(models) {
				return Choice{ModelPath: models[n-1].Path}, nil
			}
		}
		p("%sPlease choose one of the options above.%s\n", red, reset)
	}
}

// downloadMenu offers the catalog and pasted links. It returns the path of a
// downloaded file, or "" when the user went back.
func downloadMenu(r *bufio.Reader, p func(string, ...any), opt SetupOptions) (string, error) {
	for {
		p("\n%sDownload a model%s into %s\n\n", bold, reset, opt.DownloadDir)
		for i, m := range Catalog {
			mark := ""
			if st, err := os.Stat(filepath.Join(opt.DownloadDir, m.File)); err == nil && !st.IsDir() {
				mark = green + "  (downloaded)" + reset
			}
			p("  %s%2d)%s %-32s %8s  %s%s%s%s\n", cyan, i+1, reset, m.Name, humanSize(m.Size), dim, m.Note, reset, mark)
		}
		p("  %s u)%s paste a link (Hugging Face, Civitai, or any direct link to a model file)\n", cyan, reset)
		p("  %s b)%s back\n\n", cyan, reset)

		answer, err := ask(r, p, "Choose", "b")
		if err != nil {
			return "", err
		}
		var rawURL, fileName string
		switch strings.ToLower(answer) {
		case "b":
			return "", nil
		case "u":
			p("%sTip:%s on Hugging Face, copy the file's download link or its page link. On Civitai, copy the\n", dim, reset)
			p("download link, or the page link of a version (with ?modelVersionId=). Set HF_TOKEN or CIVITAI_TOKEN\n")
			p("for files that need a login.\n")
			rawURL, err = ask(r, p, "Link", "")
			if err != nil {
				return "", err
			}
			if rawURL == "" {
				continue
			}
		default:
			var n int
			if _, err := fmt.Sscanf(answer, "%d", &n); err != nil || n < 1 || n > len(Catalog) {
				p("%sPlease choose one of the options above.%s\n", red, reset)
				continue
			}
			rawURL, fileName = Catalog[n-1].URL, Catalog[n-1].File
		}

		p("%sDownloading. Ctrl+C stops it; starting the same download again resumes it.%s\n", dim, reset)
		bar := newProgressLine(p)
		path, err := opt.Download(context.Background(), rawURL, fileName, bar.update)
		bar.finish()
		if err != nil {
			return "", fmt.Errorf("download failed: %w", err)
		}
		p("%sSaved %s%s\n", green, path, reset)
		return path, nil
	}
}

// ask prints a prompt with a default answer and reads one line.
func ask(r *bufio.Reader, p func(string, ...any), prompt, def string) (string, error) {
	if def != "" {
		p("%s [%s]: ", prompt, def)
	} else {
		p("%s: ", prompt)
	}
	answer, err := readLine(r)
	if err != nil {
		return "", err
	}
	if answer == "" {
		answer = def
	}
	return answer, nil
}

// progressLine redraws one line with a bar, sizes and speed.
type progressLine struct {
	p      func(string, ...any)
	start  time.Time
	drawn  bool
	done   int64
	start0 int64 // bytes already present when the download started
}

func newProgressLine(p func(string, ...any)) *progressLine {
	return &progressLine{p: p, start: time.Now(), start0: -1}
}

func (l *progressLine) update(done, total int64) {
	if l.start0 < 0 {
		l.start0 = done
	}
	l.done = done
	speed := ""
	if secs := time.Since(l.start).Seconds(); secs > 0.5 {
		speed = fmt.Sprintf("  %s/s", humanSize(int64(float64(done-l.start0)/secs)))
	}
	if total > 0 {
		pct := int(done * 100 / total)
		l.p("\r  %s %3d%%  %s / %s%s\x1b[K", bar(int(done/1024), int(total/1024), 30), pct, humanSize(done), humanSize(total), speed)
	} else {
		l.p("\r  %s%s\x1b[K", humanSize(done), speed)
	}
	l.drawn = true
}

func (l *progressLine) finish() {
	if l.drawn {
		l.p("\n")
	}
}

func dedupeStrings(list []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range list {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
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

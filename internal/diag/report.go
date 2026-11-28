package diag

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/olecve/dreambridge/internal/sysstat"
)

// Section is one titled part of a diagnostics report.
type Section struct {
	Title string
	Lines []string
}

// ReportInput is everything a report contains besides the system section.
type ReportInput struct {
	Version  string
	SDServer string // sd-server binary, "" if none
	Sections []Section
	Failures []Failure
	LogPath  string // log file whose last lines are included
	// PrevLogPath is the previous run's log; after a crash, that is the run
	// that crashed, and its last lines show how far it got.
	PrevLogPath string
}

// WriteReport writes a diagnostics report into dir and returns its path.
// Home folder paths and anything that looks like a token are masked.
func WriteReport(ctx context.Context, dir string, in ReportInput) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "dreambridge diagnostics report\nversion %s, written %s\n", in.Version, time.Now().Format(time.RFC3339))
	b.WriteString("Paths under your home folder are shown as ~, and tokens are masked. Prompts are not logged.\n")

	sections := []Section{SystemSection(ctx), SDServerSection(ctx, in.SDServer)}
	sections = append(sections, in.Sections...)
	sections = append(sections, failureSection(in.Failures))
	if in.PrevLogPath != "" {
		sections = append(sections, Section{Title: "Previous run's last log lines (" + in.PrevLogPath + ")", Lines: tailFile(in.PrevLogPath, 200)})
	}
	if in.LogPath != "" {
		sections = append(sections, Section{Title: "Last log lines (" + in.LogPath + ")", Lines: tailFile(in.LogPath, 200)})
	}
	for _, s := range sections {
		fmt.Fprintf(&b, "\n== %s ==\n", s.Title)
		if len(s.Lines) == 0 {
			b.WriteString("(none)\n")
		}
		for _, l := range s.Lines {
			b.WriteString(l + "\n")
		}
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "dreambridge-report-"+time.Now().Format("20060102-150405")+".txt")
	if err := os.WriteFile(path, []byte(Redact(b.String())), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// SystemSection describes the computer: OS, CPU, memory and GPU.
func SystemSection(ctx context.Context) Section {
	lines := []string{
		fmt.Sprintf("os: %s/%s, go %s, %d CPUs", runtime.GOOS, runtime.GOARCH, runtime.Version(), runtime.NumCPU()),
	}
	var s sysstat.Sampler
	if smp, err := s.Sample(0); err == nil {
		lines = append(lines, fmt.Sprintf("memory: %.1f GB used of %.1f GB", float64(smp.MemUsed)/(1<<30), float64(smp.MemTotal)/(1<<30)))
	}
	if p := sysstat.ReadPower(); p.Known {
		src := "AC"
		if p.OnBattery {
			src = "battery"
		}
		lines = append(lines, fmt.Sprintf("power: %s, battery %d%%", src, p.Percent))
	} else {
		lines = append(lines, "power: unknown (desktop, or not readable)")
	}
	var gs sysstat.GPUSampler
	defer gs.Close()
	gs.Read() // load is measured between two readings
	time.Sleep(500 * time.Millisecond)
	for _, g := range gs.Read() {
		lines = append(lines, fmt.Sprintf("gpu reading: %s, load %.0f%%, memory %.1f/%.1f GB, %.0f °C, %.0f W (-1: unknown)",
			g.Name, g.Busy, float64(g.MemUsed)/(1<<30), float64(g.MemTotal)/(1<<30), g.TempC, g.PowerW))
	}
	lines = append(lines, "gpu:")
	for _, l := range gpuInfo(ctx) {
		lines = append(lines, "  "+l)
	}
	return Section{Title: "System", Lines: lines}
}

// gpuInfo asks the system's own tool about the graphics hardware and driver.
func gpuInfo(ctx context.Context) []string {
	var name string
	var args []string
	switch runtime.GOOS {
	case "darwin":
		name, args = "system_profiler", []string{"SPDisplaysDataType"}
	case "windows":
		name, args = "powershell", []string{"-NoProfile", "-Command",
			"Get-CimInstance Win32_VideoController | Format-List Name,DriverVersion,DriverDate,AdapterRAM,VideoProcessor"}
	default:
		name, args = "sh", []string{"-c", "lspci 2>/dev/null | grep -Ei 'vga|3d|display'; ls /dev/dri 2>/dev/null"}
	}
	out := runTool(ctx, name, args...)
	if len(out) == 0 {
		return []string{"(could not read GPU information)"}
	}
	return out
}

// SDServerSection shows the sd-server binary and its version.
func SDServerSection(ctx context.Context, bin string) Section {
	if bin == "" {
		return Section{Title: "sd-server", Lines: []string{"not found"}}
	}
	lines := []string{"path: " + bin}
	if v := runTool(ctx, bin, "--version"); len(v) > 0 {
		lines = append(lines, "version: "+v[0])
	} else {
		lines = append(lines, "version: (sd-server --version gave no answer)")
	}
	return Section{Title: "sd-server", Lines: lines}
}

func failureSection(fails []Failure) Section {
	var lines []string
	for i := len(fails) - 1; i >= 0; i-- {
		f := fails[i]
		lines = append(lines, fmt.Sprintf("%s  %s: %s", f.Time.Format(time.RFC3339), f.Kind, f.Error))
		if f.Model != "" {
			lines = append(lines, "  model: "+f.Model)
		}
		if f.Hint != "" {
			lines = append(lines, "  likely cause: "+f.Hint)
		}
		for _, o := range f.Output {
			lines = append(lines, "  | "+o)
		}
	}
	return Section{Title: "Failures (newest first)", Lines: lines}
}

// runTool runs a command with a time limit and returns its non-empty
// output lines, or nil if it fails.
func runTool(ctx context.Context, name string, args ...string) []string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil && len(out) == 0 {
		return nil
	}
	var lines []string
	for _, l := range strings.Split(string(out), "\n") {
		if l = strings.TrimRight(l, " \r"); strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

// tailFile returns the last n lines of a file.
func tailFile(path string, n int) []string {
	f, err := os.Open(path)
	if err != nil {
		return []string{"(cannot read: " + err.Error() + ")"}
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
		if len(lines) > n {
			lines = lines[1:]
		}
	}
	return lines
}

// secretRe matches a key that names a secret, anywhere in a word
// (access_token, X-Amz-Signature, client_secret), and its value: a quoted
// string, or everything up to a separator.
var secretRe = regexp.MustCompile(`(?i)\b([a-z0-9_-]*(?:token|api[_-]?key|secret|password|passwd|signature|credential|authorization))(["']?\s*[=:]\s*)("[^"]*"|'[^']*'|(?:bearer\s+)?[^\s&"',;]+)`)

// promptRe matches prompt values, which sd-server prints in its debug output
// and older dreambridge versions logged.
var promptRe = regexp.MustCompile(`(?i)\b((?:negative_)?prompt)(["']?\s*[=:]\s*).*$`)

// Redact masks secrets and prompts, and replaces the home folder with ~
// (also in the escaped form log lines use on Windows).
func Redact(s string) string {
	s = secretRe.ReplaceAllString(s, "${1}${2}***")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = promptRe.ReplaceAllString(l, "${1}${2}[removed]")
	}
	s = strings.Join(lines, "\n")
	for _, env := range []string{"HF_TOKEN", "CIVITAI_TOKEN"} {
		if v := os.Getenv(env); len(v) >= 6 {
			s = strings.ReplaceAll(s, v, "***")
		}
	}
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		for _, form := range []string{home, strings.ReplaceAll(home, `\`, `\\`), strings.ReplaceAll(home, `\`, "/")} {
			s = strings.ReplaceAll(s, form, "~")
		}
	}
	return s
}

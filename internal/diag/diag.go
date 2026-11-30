// Package diag records failures with their likely cause, so the user can see
// why something did not work: what failed, the error, the last lines of
// sd-server's output at that moment, and a hint in plain words.
package diag

import (
	"bytes"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Kind says what failed.
type Kind string

const (
	KindStart    Kind = "start"            // sd-server could not be started
	KindCrash    Kind = "crash"            // sd-server exited by itself
	KindGenerate Kind = "generate"         // a generation failed
	KindUpscale  Kind = "upscale"          // an upscale failed
	KindDownload Kind = "download"         // a model download failed
	KindSave     Kind = "save"             // a copy of a generated image was not saved
	KindUnclean  Kind = "unclean shutdown" // the previous run ended abruptly
)

// Failure is one recorded failure.
type Failure struct {
	Time   time.Time
	Kind   Kind
	Error  string   // the error message
	Model  string   // model file name, if any
	Hint   string   // likely cause and what to try, or ""
	Output []string // last lines of sd-server's output at that moment
}

// MaxFailures is how many failures a Recorder keeps.
const MaxFailures = 20

// Recorder keeps the most recent failures. It is safe for concurrent use.
type Recorder struct {
	mu   sync.Mutex
	list []Failure
}

// Add records f, filling in its time and hint when they are empty.
func (r *Recorder) Add(f Failure) Failure {
	if f.Time.IsZero() {
		f.Time = time.Now()
	}
	if f.Hint == "" {
		f.Hint = Explain(f.Error, f.Output)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.list = append(r.list, f)
	if len(r.list) > MaxFailures {
		r.list = append(r.list[:0], r.list[len(r.list)-MaxFailures:]...)
	}
	return f
}

// List returns the recorded failures, oldest first.
func (r *Recorder) List() []Failure {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Failure(nil), r.list...)
}

// Tail is an io.Writer that keeps the last lines written to it. sd-server's
// output goes through one, so a failure can show what sd-server said last.
type Tail struct {
	mu      sync.Mutex
	max     int
	lines   []string
	partial []byte
}

// NewTail keeps the last max lines.
func NewTail(max int) *Tail { return &Tail{max: max} }

func (t *Tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	data := append(t.partial, p...)
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(string(data[:i]), "\r")
		data = data[i+1:]
		if strings.TrimSpace(line) == "" {
			continue
		}
		t.lines = append(t.lines, line)
		if len(t.lines) > t.max {
			t.lines = append(t.lines[:0], t.lines[len(t.lines)-t.max:]...)
		}
	}
	t.partial = append(t.partial[:0], data...)
	return len(p), nil
}

// Lines returns the kept lines, oldest first, including an unfinished last one.
func (t *Tail) Lines() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := append([]string(nil), t.lines...)
	if s := strings.TrimSpace(string(t.partial)); s != "" {
		out = append(out, s)
	}
	return out
}

// Reset forgets the kept lines, for example when a new sd-server starts.
func (t *Tail) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lines, t.partial = nil, nil
}

// rule maps known error texts to a hint. The first match wins, so more
// specific rules come first.
type rule struct {
	re   *regexp.Regexp
	hint string
}

var rules = []rule{
	{regexp.MustCompile(`(?i)cannot make enough memory available`),
		"The model does not fit in the GPU's memory. GPUs with little memory, like the integrated GPU of an Intel Mac, hit this with SD 1.5 models. Use a smaller model, such as the SDXS-512 test model from the download list, or choose CPU only (s), which works but is slow."},
	{regexp.MustCompile(`(?i)out ?of ?(device )?memory|outofdevicememory|failed to allocate|cudamalloc failed|insufficient memory|not enough memory|alloc.*fail|0xc0000017|exit status -1073741801`),
		"The GPU (or the computer) ran out of memory. Try a smaller image size, a smaller or quantized (.gguf) model, or start sd-server with --vae-tiling (dreambridge -model file -- --vae-tiling)."},
	{regexp.MustCompile(`(?i)unsupported image upscaler weights|upscaler loading failed`),
		"sd-server cannot use this upscaler. It runs 4x ESRGAN models, such as RealESRGAN x4plus and its anime 6B version, and MoSR models; others, for example RealESRGAN x2plus or the UltraSharpV2 models, do not load. Pick another upscaler, or download one from the picker's Upscalers list."},
	{regexp.MustCompile(`(?i)bad cpu type|exec format error|not a valid win32 application|%1 is not a valid`),
		"This sd-server binary is built for another CPU or system, for example the Apple Silicon build on an Intel Mac. Use the package for this computer."},
	{regexp.MustCompile(`(?i)0xc0000135|\.dll was not found|dll.*(missing|not found)|library not loaded|cannot open shared object`),
		"A library sd-server needs is missing. Keep all files from the stable-diffusion.cpp package (the .dll files on Windows) next to sd-server, and update the graphics driver."},
	{regexp.MustCompile(`(?i)device[ _-]?lost|errordevicelost|vk_error_device_lost|gpu hang|tdr`),
		"The graphics driver stopped responding and was reset (Windows does this when the GPU is busy with one task for about 2 seconds; a driver or power problem does it too). Turn on safe mode (s), update the graphics driver, and plug in the charger."},
	{regexp.MustCompile(`(?i)vulkan.*(no devices|not found|failed|error)|no vulkan|ggml_vulkan: no`),
		"Vulkan could not use the GPU. Update the graphics driver, or check that the GPU supports Vulkan."},
	{regexp.MustCompile(`(?i)metal.*(failed|error|not supported)`),
		"Metal could not use the GPU. On an Intel Mac, try the CPU-only sd-server (start-cpu.sh)."},
	{regexp.MustCompile(`(?i)cannot read model family|unknown model|failed to load model|load.*model.*fail|invalid magic|not a valid gguf|unsupported (model|tensor|dtype)|get sd version from file failed`),
		"sd-server could not load this model. The file may be incomplete (download it again), a model type sd-server does not support, or need extra files such as a text encoder or VAE (see the stable-diffusion.cpp model docs)."},
	{regexp.MustCompile(`(?i)no such file|cannot find the file|file not found|failed to open`),
		"A file was not found. Check the model path, and that the file is not still downloading."},
	{regexp.MustCompile(`(?i)address already in use|only one usage of each socket address|bind.*fail`),
		"A port is already in use, maybe by an sd-server or dreambridge that is still running. Close it, or restart the computer."},
	{regexp.MustCompile(`(?i)signal: killed|exit status 137`),
		"sd-server was killed, most likely because the computer ran out of memory. Try a smaller model or image size."},
	{regexp.MustCompile(`(?i)did not shut down cleanly`),
		"If the whole computer restarted, the GPU's peak load likely hit a driver, power or heat problem. Safe mode (s) avoids the biggest load spike; CPU only (s twice) does not use the GPU at all. Also plug in the charger, update the graphics driver, and check Event Viewer (Windows Logs → System) for Kernel-Power 41 or a BugCheck."},
	{regexp.MustCompile(`(?i)not ready|not reachable|no models loaded`),
		"sd-server is not ready yet. Large models take a while to load; if this lasts minutes, look at sd-server's output below."},
	{regexp.MustCompile(`(?i)needs a login|HTTP 401|HTTP 403`),
		"The file needs an account. Set HF_TOKEN (Hugging Face) or CIVITAI_TOKEN (Civitai) before starting dreambridge."},
	{regexp.MustCompile(`(?i)returned a web page`),
		"The link opens a web page, not the file. Copy the file's download link instead."},
	{regexp.MustCompile(`(?i)permission denied|access is denied|read-only file system`),
		"dreambridge may not write there. Check the folder's permissions, or move the dreambridge folder somewhere you own, such as your home folder."},
	{regexp.MustCompile(`(?i)download stalled|download interrupted|download incomplete`),
		"The connection kept dropping or stalling, even after resuming by itself several times. On Wi-Fi: turn off power saving for the Wi-Fi adapter (Device Manager, the adapter, Power Management), keep the computer from sleeping and plugged in, or use a cable. Then choose the download again: it resumes from where it stopped."},
	{regexp.MustCompile(`(?i)no space left|disk full|not enough space`),
		"The disk is full. Free some space; model files are large."},
}

// Explain returns a hint for an error message and sd-server's output, or ""
// when nothing known matches. The error is checked first, then the output
// from the newest line back.
func Explain(errMsg string, output []string) string {
	for _, r := range rules {
		if r.re.MatchString(errMsg) {
			return r.hint
		}
	}
	for i := len(output) - 1; i >= 0; i-- {
		for _, r := range rules {
			if r.re.MatchString(output[i]) {
				return r.hint
			}
		}
	}
	return ""
}

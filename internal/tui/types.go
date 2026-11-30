package tui

import (
	"context"

	"github.com/olecve/dreambridge/internal/diag"
	"github.com/olecve/dreambridge/internal/modelinfo"
	"github.com/olecve/dreambridge/internal/selftest"
	"github.com/olecve/dreambridge/internal/sysstat"
)

// Choice is the model to run.
type Choice struct {
	Fake      bool   // the fake engine: test images, no model
	ModelPath string // a model file for sd-server
	External  bool   // an sd-server that is already running (-sd-url)
}

// Status describes the running bridge for the dashboard.
type Status struct {
	Engine      string // "fake", "sd-server" or "none"
	Model       string // file name or catalog name
	ControlPort int    // 0 when the control port is off
	GenPort     int
	LocalOnly   bool
	Addrs       []string // LAN addresses, see LANAddrs
	LogPath     string
	OutputsDir  string
	// PID is the sd-server process started by dreambridge, or 0.
	PID int
	// Hosts are the addresses clients should use: the LAN addresses and
	// localhost, or the one address given with -host.
	Hosts []string
	// Listening are the addresses the ports are bound to, like "*:8081".
	Listening []string
	// Mode is the GPU mode the model in use started with; ModeNext is the
	// setting for the next start.
	Mode, ModeNext GPUMode
	// IGPU names the integrated GPU, or is "" when there is none (or it is
	// not known yet). The integrated GPU mode is offered only with one.
	IGPU string
	// IGPUPending is true while the integrated GPU is being looked for.
	IGPUPending bool
	// LoRADir is the LoRA folder of the running sd-server, or "".
	LoRADir string
	// ModelFamily is the model's family (SD 1.5, SDXL...), or "" when it is
	// not known; LoRAs must match it.
	ModelFamily modelinfo.Family
	// ModelFamilySure is ModelFamily from the model's header or catalog
	// entry only: the bridge leaves out LoRAs only on that evidence.
	ModelFamilySure modelinfo.Family
	// LoRAResults are sd-server's reports on the LoRAs it applied, by path
	// inside the LoRA folder (LoRA.Rel), from its output.
	LoRAResults map[string]LoRAResult
}

// Backend is what the terminal UI controls.
type Backend interface {
	// Use switches to a model. It returns once the engine is started; the
	// model may still be loading (see Health).
	Use(Choice) error
	Health(context.Context) error
	// SelfTest generates one image through the bridge's own API.
	SelfTest(context.Context) (selftest.Result, error)
	Status() Status
	// Failures returns recent failures, oldest first.
	Failures() []diag.Failure
	// RecordFailure adds a failure seen by the UI, such as a download.
	RecordFailure(diag.Kind, error)
	// Report writes a diagnostics report with extra sections and returns
	// its path.
	Report(context.Context, []diag.Section) (string, error)
	// SetMode sets the GPU mode for the next model start; Restart starts
	// the model in use again, to apply it now.
	SetMode(GPUMode)
	Restart() error
	// DetectIGPU looks for an integrated GPU in the background, once; the
	// integrated GPU mode is offered when Status().IGPU is set.
	DetectIGPU()
	// LoRAs returns the LoRAs applied to every generation; SetLoRAs
	// replaces them. The API has no LoRA field, so they are
	// chosen here and take effect from the next generation.
	LoRAs() []LoRA
	SetLoRAs([]LoRA)
	// ResetSettings puts the saved choices back to the defaults: normal GPU
	// mode for the next start, no LoRAs, no last model. An error means they
	// were reset for this run but could not be saved.
	ResetSettings() error
}

// LoRAResult is what sd-server reported when it last applied a LoRA: how
// many of its weight tensors it applied and skipped, out of Total.
type LoRAResult struct {
	Applied, Skipped, Total int
}

// LoRA is an active LoRA: its path inside the LoRA folder (LoRAFile.Rel)
// and its weight, usually between 0 and 1.
type LoRA struct {
	Rel    string
	Weight float64
}

// DownloadFunc downloads rawURL into the models folder and returns the
// saved file's path. fileName may be empty; then the server or link names it.
type DownloadFunc func(ctx context.Context, rawURL, fileName string, progress func(done, total int64)) (string, error)

// Options configures Run.
type Options struct {
	Backend Backend
	State   *State
	Version string

	SDServer    string   // sd-server binary found, or ""
	ModelDirs   []string // folders searched for models
	DownloadDir string   // where downloads are saved; "" turns downloading off
	Download    DownloadFunc
	// DownloadUpscaler downloads into the "upscalers" folder of
	// DownloadDir; nil hides the upscaler downloads.
	DownloadUpscaler DownloadFunc
	// DownloadLoRA downloads into the "loras" folder of DownloadDir; nil
	// hides the LoRA downloads.
	DownloadLoRA DownloadFunc

	// Start, if set, is started right away and the picker is skipped.
	Start *Choice
	// OpenFolder shows a folder in the system's file manager.
	OpenFolder func(path string) error
	// Stats reads CPU and memory use, of the system and of process pid
	// (0 for none). Nil hides the stats line.
	Stats func(pid int) (sysstat.Sample, error)
	// Power reads the power source; nil hides it.
	Power func() sysstat.Power
	// GPUs reads GPU load, memory, temperature and power; nil hides the
	// GPU line. It is called from one goroutine at a time.
	GPUs func() []sysstat.GPU
	// GPUMemory returns the GPU sd-server uses by default and how much
	// memory a model can use on it (0 if unknown). The picker marks which
	// catalog models fit. It may be slow; it runs once, in the background.
	// Nil hides the marks.
	GPUMemory func() (name string, bytes uint64)
	// Analyze reads the logs for the analysis screen; nil hides it.
	Analyze func() diag.Analysis
	// LastModel is the model file started last; the picker starts with it
	// selected.
	LastModel string
	// NoMouse turns off mouse and touch input, so the terminal can select
	// text again with a plain drag.
	NoMouse bool
	// Notice, if set, is shown in the picker and on the dashboard, for
	// example that the previous run ended abruptly.
	Notice string
}

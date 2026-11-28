package tui

import (
	"context"

	"github.com/olecve/dreambridge/internal/diag"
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
	// SafeMode is whether the model in use started in safe mode; SafeNext
	// is the setting for the next start.
	SafeMode, SafeNext bool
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
	// SetSafeMode turns safe mode on or off for the next model start;
	// Restart starts the model in use again, to apply it now.
	SetSafeMode(bool)
	Restart() error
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

	// Start, if set, is started right away and the picker is skipped.
	Start *Choice
	// OpenFolder shows a folder in the system's file manager.
	OpenFolder func(path string) error
	// Stats reads CPU and memory use, of the system and of process pid
	// (0 for none). Nil hides the stats line.
	Stats func(pid int) (sysstat.Sample, error)
	// Power reads the power source; nil hides it.
	Power func() sysstat.Power
	// Notice, if set, is shown in the picker and on the dashboard, for
	// example that the previous run ended abruptly.
	Notice string
}

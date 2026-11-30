// Command dreambridge serves an image generation HTTP API on a desktop
// machine, for now compatible with the Local Dream app's, and forwards the
// work to an image generation engine.
//
// Engines:
//
//	fake      no model needed; draws test patterns (for client testing)
//	sdserver  stable-diffusion.cpp's sd-server (Metal on macOS, Vulkan on Windows)
//
// Examples:
//
//	dreambridge                         model picker, then the dashboard
//	dreambridge -model model.gguf       sd-server with this model
//	dreambridge -model model.gguf -test generate one test image and exit
//	dreambridge -engine fake            test images, no model
//	dreambridge -engine sdserver -sd-url http://127.0.0.1:1234   use a running sd-server
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/olecve/dreambridge/internal/diag"
	"github.com/olecve/dreambridge/internal/modelinfo"
	"github.com/olecve/dreambridge/internal/server"
	"github.com/olecve/dreambridge/internal/sysstat"
	"github.com/olecve/dreambridge/internal/tui"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// Catalog defaults when no flag sets them.
const (
	defaultSteps = 20
	defaultCFG   = 7.0
	defaultSize  = 512
)

var errSDServerNotFound = errors.New(`sd-server not found: put the stable-diffusion.cpp files in a "sdcpp" folder next to dreambridge, or pass -sd-server-bin`)

type config struct {
	engine        string
	host          string
	localOnly     bool
	port          int
	controlPort   int
	plain         bool
	saveImages    bool // save a copy of every generated image
	noMouse       bool // no mouse or touch input in the terminal UI
	resetSettings bool // put the saved choices back to the defaults first
	selfTest      bool
	mode          tui.GPUMode // how much sd-server uses the GPU
	igpuBackend   string      // sd-server backend of the integrated GPU, for ModeIGPU
	report        bool
	checkLogs     bool

	fakeStepDelay time.Duration

	model       string // model file for sd-server (-model)
	sdURL       string
	sdServerBin string
	sdArgs      []string
	// upscalers are the upscaler files offered with this model; sd-server
	// gets --model-dir over them, since DGL jobs load models only there.
	upscalers []string
	// loraDir is the LoRA folder sd-server gets as --lora-model-dir.
	loraDir string
	// family is the model's family, for matching LoRAs; familySure is the
	// same from its header or catalog entry only, for leaving LoRAs out.
	family, familySure modelinfo.Family

	modelID   string
	modelName string
	modelSize int
	isSDXL    bool
	steps     int
	cfg       float64
	scheduler string

	// set holds the flags given on the command line.
	set map[string]bool
}

func main() {
	os.Exit(run(parseFlags()))
}

// addModeFlags adds -safe, -igpu and -cpu-only. They are boolean flags, so
// "-igpu" works alone and does not take the next argument as its value.
func addModeFlags(fs *flag.FlagSet, mode *tui.GPUMode) {
	add := func(name string, m tui.GPUMode, usage string) {
		fs.BoolFunc(name, usage, func(v string) error {
			on, err := strconv.ParseBool(v)
			if err != nil {
				return fmt.Errorf("-%s takes no value", name)
			}
			if on {
				*mode = m
			}
			return nil
		})
	}
	add("safe", tui.ModeSafe, "safe mode: decode images on the CPU, in tiles, to avoid the GPU's biggest load spike (s cycles modes in the terminal UI)")
	add("igpu", tui.ModeIGPU, "integrated GPU: run on the built-in GPU instead of the dedicated one (far less power, faster than the CPU)")
	add("cpu-only", tui.ModeCPU, "CPU only: do not use the GPU at all; slow, but works when the GPU crashes the computer")
}

func parseFlags() config {
	c := config{set: map[string]bool{}}
	flag.StringVar(&c.engine, "engine", "fake", "engine: fake or sdserver (default sdserver when -model is given)")
	flag.StringVar(&c.model, "model", "", "model file for sd-server; starts sd-server automatically")
	flag.BoolVar(&c.selfTest, "test", false, "generate one test image into the outputs folder, print the result and exit")
	flag.BoolVar(&c.checkLogs, "check-logs", false, "read the logs of the last runs, print what looks suspicious (crashes, how far they got, the last readings, errors) and exit")
	flag.BoolVar(&c.report, "report", false, "write a diagnostics report (system, GPU, sd-server, last run's log) into the outputs folder and exit")
	addModeFlags(flag.CommandLine, &c.mode)
	flag.BoolVar(&c.localOnly, "local-only", false, "listen on 127.0.0.1 only, so other devices cannot connect")
	flag.StringVar(&c.host, "host", "", "address to listen on (default: all interfaces)")
	flag.Bool("listen-all", false, "deprecated: listening on all interfaces is now the default")
	flag.IntVar(&c.port, "port", 8081, "generation port (/generate, /health, /tokenize, /upscale)")
	flag.IntVar(&c.controlPort, "control-port", 8808, "host-mode control port (/info, /models, /select, /status, /stop); 0 disables it")
	flag.BoolVar(&c.plain, "plain", false, "plain log output instead of the terminal UI")
	flag.BoolVar(&c.resetSettings, "reset-settings", false, "reset the saved settings (GPU mode, LoRAs, last model) to the defaults, then start as usual")
	flag.BoolVar(&c.noMouse, "no-mouse", false, "no mouse or touch input in the terminal UI, so a plain drag selects text")
	flag.BoolVar(&c.saveImages, "save-images", true, "save a copy of every generated image in the outputs folder (outputs/images/<date>); -save-images=false turns it off")
	flag.DurationVar(&c.fakeStepDelay, "fake-step-delay", 100*time.Millisecond, "fake engine: time per step")
	flag.StringVar(&c.sdURL, "sd-url", "http://127.0.0.1:1234", "sdserver engine: sd-server address")
	flag.StringVar(&c.sdServerBin, "sd-server-bin", "", "sdserver engine: sd-server binary to start (default: found next to dreambridge); arguments after -- are passed to it")
	flag.StringVar(&c.modelID, "model-id", "", "model id in the /models catalog (default: model file name)")
	flag.StringVar(&c.modelName, "model-name", "", "model name in the /models catalog (default: model id)")
	flag.IntVar(&c.modelSize, "model-size", defaultSize, "model's native generation size in the catalog")
	flag.BoolVar(&c.isSDXL, "sdxl", false, "mark the model as SDXL in the catalog")
	flag.IntVar(&c.steps, "default-steps", defaultSteps, "default steps in the catalog (also used by -test)")
	flag.Float64Var(&c.cfg, "default-cfg", defaultCFG, "default CFG in the catalog (also used by -test)")
	flag.StringVar(&c.scheduler, "default-scheduler", "dpm", "default scheduler in the catalog (an API scheduler name, like dpm or euler_a)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: %s [flags] [-- sd-server args]\n\nWith no flags in a terminal, a model picker opens.\n\n", filepath.Base(os.Args[0]))
		flag.PrintDefaults()
	}
	flag.Parse()
	if *showVersion {
		fmt.Println("dreambridge", version)
		os.Exit(0)
	}
	flag.Visit(func(f *flag.Flag) { c.set[f.Name] = true })
	c.sdArgs = flag.Args()
	return c
}

func run(cfg config) int {
	if cfg.report {
		return writeOfflineReport()
	}
	if cfg.checkLogs {
		fmt.Print(diag.AnalyzeLogs(logDir(), liveLog()).Text())
		return 0
	}
	if err := finishConfig(&cfg); err != nil {
		fmt.Fprintln(os.Stderr, "dreambridge:", err)
		return 2
	}
	useTUI := !cfg.plain && !cfg.selfTest && tui.IsTerminal(os.Stdout) && tui.IsTerminal(os.Stdin)

	// Logging: the terminal UI owns the screen, so logs go to its log pane;
	// in plain mode they go to stderr. Both also go to a file per run.
	var logOut io.Writer = os.Stderr
	var state *tui.State
	if useTUI {
		state = tui.NewState()
		logOut = state
	}
	logPath := ""
	if f, path, err := openLogFile(time.Now()); err == nil {
		sf := newSyncedFile(f)
		defer sf.Close()
		logOut, logPath = io.MultiWriter(logOut, sf), path
	} else {
		fmt.Fprintln(os.Stderr, "dreambridge: no log file:", err)
	}
	log := slog.New(slog.NewTextHandler(logOut, &slog.HandlerOptions{ReplaceAttr: shortTime}))
	// "started" says this log ends with "dreambridge stopped" when the run
	// ends normally; the log check tells a crash from older logs by it.
	log.Info("dreambridge started", "version", version, "os", runtime.GOOS+"/"+runtime.GOARCH)
	defer log.Info("dreambridge stopped")

	var events server.Events
	if state != nil {
		events = state
	}
	rt := newBridge(cfg, log, logOut, logPath, events)

	// The user's saved choices: the GPU mode (unless a flag gives one for
	// this run), the LoRAs and the last model.
	if cfg.resetSettings {
		if err := saveSettings(settingsPath(), settings{}); err != nil {
			log.Warn("cannot reset settings", "err", err)
		} else {
			log.Info("settings reset to the defaults", "path", settingsPath())
		}
	}
	saved, err := loadSettings(settingsPath())
	if err != nil {
		log.Warn("settings not loaded; using the defaults", "err", err)
	}
	rt.restore(settingsPath(), saved)
	if cfg.mode == "" && !modeFlagSet(cfg) {
		cfg.mode = saved.Mode
	}

	// A run that ended abruptly (often the whole computer crashing under GPU
	// load) turns on safe mode, unless a mode was given on the command line.
	if cfg.mode == "" {
		cfg.mode = tui.ModeNormal
	}
	notice := ""
	if prev, unclean := previousUncleanExit(); unclean {
		notice = prev.describe()
		if mode, forced := crashMode(cfg); forced {
			cfg.mode = mode
			notice += ". Safe mode is on for this run (s switches modes; CPU only does not use the GPU at all)."
		}
		log.Warn("previous run ended abruptly", "started", prev.Started, "model", prev.Model, "mode", prev.Mode, "mode_now", cfg.mode)
		rt.failures.Add(diag.Failure{Kind: diag.KindUnclean, Error: prev.describe(), Model: filepath.Base(prev.Model)})
	}
	rt.initMode(cfg.mode) // not saved: a flag or a crash applies to this run only
	if err := rt.Listen(); err != nil {
		fmt.Fprintln(os.Stderr, "dreambridge:", err)
		return 1
	}
	// After Listen: a second start on the same ports fails above, and must
	// not replace the marker of the dreambridge that runs.
	writeMarker(runMarker{PID: os.Getpid(), Started: time.Now(), Mode: string(cfg.mode), LogPath: logPath})
	defer removeMarker()
	defer rt.Close()
	rt.StartMonitor()

	// The model to start with. With no flags, the picker chooses it.
	var start *tui.Choice
	if choosesModel(cfg) || !useTUI {
		start = initialChoice(cfg)
	}

	if useTUI {
		dirs := modelDirs()
		dlDir := downloadDir(dirs)
		err := tui.Run(tui.Options{
			Backend: rt, State: state, Version: version,
			SDServer: findSDServer(), ModelDirs: dirs,
			DownloadDir: dlDir, Download: downloadInto(dlDir),
			DownloadUpscaler: downloadUpscalersInto(filepath.Join(dlDir, tui.UpscalersDir)),
			DownloadLoRA:     downloadLoRAsInto(filepath.Join(dlDir, tui.LoRAsDir)),
			Start:            start, OpenFolder: openFolder,
			Stats:     (&sysstat.Sampler{}).Sample,
			Power:     sysstat.ReadPower,
			GPUs:      (&sysstat.GPUSampler{}).Read,
			GPUMemory: gpuMemory(cfg.sdArgs),
			Analyze: func() diag.Analysis {
				return diag.AnalyzeLogs(logDir(), logPath)
			},
			Notice:    notice,
			NoMouse:   cfg.noMouse,
			LastModel: rt.LastModel(),
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, "dreambridge:", err)
			return 1
		}
		fmt.Fprintln(os.Stderr, "Stopping dreambridge…")
		return 0
	}

	if err := rt.Use(*start); err != nil {
		log.Error("cannot start the model", "err", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if cfg.selfTest {
		return runSelfTest(ctx, rt, log)
	}
	select {
	case <-ctx.Done():
		log.Info("shutting down")
		return 0
	case err := <-rt.childErr:
		log.Error("exiting", "err", err)
		return 1
	case err := <-rt.serveErr:
		log.Error("exiting", "err", err)
		return 1
	}
}

// runSelfTest waits for the engine and generates one test image.
func runSelfTest(ctx context.Context, rt *bridge, log *slog.Logger) int {
	log.Info("waiting for the engine to be ready")
	if err := rt.WaitReady(ctx, 10*time.Minute); err != nil {
		log.Error("test failed: engine not ready", "err", err)
		printLastFailure(rt)
		return 1
	}
	log.Info("generating a test image")
	res, err := rt.SelfTest(ctx)
	if err != nil {
		log.Error("test failed", "err", err)
		printLastFailure(rt)
		return 1
	}
	fmt.Printf("Test image: %s\n", res.Path)
	fmt.Printf("Size: %dx%d, generation: %dms (first step %dms), total with transfer: %s\n",
		res.Width, res.Height, res.GenMs, res.FirstStepMs, res.Took.Round(time.Millisecond))
	if res.Warning != "" {
		fmt.Printf("Warning: %s\n", res.Warning)
		return 1
	}
	return 0
}

// writeOfflineReport writes a report without starting anything, for when
// dreambridge itself does not start: the system, sd-server, and the log of
// the last run.
func writeOfflineReport() int {
	logs := diag.RunLogs(logDir())
	last := ""
	if len(logs) > 0 {
		last = logs[len(logs)-1]
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	path, err := diag.WriteReport(ctx, outputsDir(), diag.ReportInput{
		Version: version, SDServer: findSDServer(), LogPath: last,
		Sections: []diag.Section{{Title: "Folders", Lines: []string{
			"models: " + strings.Join(modelDirs(), ", "), "logs: " + logDir(), "outputs: " + outputsDir(),
			"settings: " + offlineSettingsSummary(settingsPath()),
		}}, diag.AnalyzeLogs(logDir(), liveLog()).Section()},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "dreambridge: cannot write the report:", err)
		return 1
	}
	fmt.Println("Report written:", path)
	fmt.Println("Send this file when asking for help. Tokens and your home folder path are masked.")
	return 0
}

// printLastFailure explains the latest failure on stdout, with sd-server's
// last output lines.
func printLastFailure(rt *bridge) {
	list := rt.Failures()
	if len(list) == 0 {
		return
	}
	f := list[len(list)-1]
	fmt.Printf("\nFailure (%s): %s\n", f.Kind, f.Error)
	if f.Hint != "" {
		fmt.Printf("Likely cause: %s\n", f.Hint)
	}
	if len(f.Output) > 0 {
		fmt.Println("Last sd-server output:")
		for _, l := range f.Output {
			fmt.Println("  " + l)
		}
	}
}

// initialChoice turns the command-line flags into a model choice.
func initialChoice(c config) *tui.Choice {
	switch {
	case c.engine == "fake":
		return &tui.Choice{Fake: true}
	case c.model != "":
		return &tui.Choice{ModelPath: c.model}
	default:
		return &tui.Choice{External: true}
	}
}

// finishConfig checks the flags and fills in defaults.
func finishConfig(c *config) error {
	if c.model != "" && !c.set["engine"] {
		c.engine = "sdserver"
	}
	if c.engine != "fake" && c.engine != "sdserver" {
		return fmt.Errorf("unknown engine %q (want fake or sdserver)", c.engine)
	}
	if c.engine == "sdserver" && c.model != "" && c.sdServerBin == "" {
		if c.sdServerBin = findSDServer(); c.sdServerBin == "" {
			return errSDServerNotFound
		}
	}
	if c.localOnly {
		c.host = "127.0.0.1"
	}
	*c = withModel(*c, *initialChoice(*c))
	return nil
}

// withModel returns c set up for choice: the engine, the model file, and the
// catalog entry derived from the file name, unless flags set them.
func withModel(c config, choice tui.Choice) config {
	switch {
	case choice.Fake:
		c.engine, c.model = "fake", ""
	case choice.ModelPath != "":
		c.engine, c.model = "sdserver", choice.ModelPath
	case choice.External:
		c.engine, c.model = "sdserver", ""
	}
	if !c.set["model-id"] {
		c.modelID = c.engine
		if c.model != "" {
			c.modelID = strings.TrimSuffix(filepath.Base(c.model), filepath.Ext(c.model))
		}
	}
	if !c.set["model-name"] {
		c.modelName = c.modelID
	}
	if !c.set["default-steps"] {
		c.steps = defaultSteps
	}
	if !c.set["default-cfg"] {
		c.cfg = defaultCFG
	}
	if !c.set["sdxl"] {
		c.isSDXL = false
	}
	if !c.set["model-size"] {
		c.modelSize = defaultSize
	}
	name := strings.ToLower(filepath.Base(c.model))
	if strings.Contains(name, "sdxs") {
		// SDXS is a one-step model; other settings give broken images.
		if !c.set["default-steps"] {
			c.steps = 1
		}
		if !c.set["default-cfg"] {
			c.cfg = 1
		}
	}
	if strings.Contains(name, "lightning") {
		// Lightning models are distilled for a few steps at low CFG.
		if !c.set["default-steps"] {
			c.steps = 6
		}
		if !c.set["default-cfg"] {
			c.cfg = 2
		}
	}
	// "sdxl", "sd_xl_base", "cyberrealisticXL"... but not "sdxs".
	if strings.Contains(name, "xl") && !c.set["sdxl"] && !c.set["model-size"] {
		c.isSDXL, c.modelSize = true, 1024
	}
	return c
}

// keepLogs is how many log files of earlier runs are kept.
const keepLogs = 10

// testLogDir replaces the log folder in tests, so they do not touch the
// user's cache folder.
var testLogDir string

// logDir is where log files and the run marker go: a "logs" folder next to
// dreambridge, so they are easy to find and send, or the user's cache folder
// when the program's folder cannot be written (for example Program Files).
func logDir() string {
	if testLogDir != "" {
		return testLogDir
	}
	logDirOnce.Do(func() { logDirPath = chooseLogDir(appDir(), cacheLogDir()) })
	return logDirPath
}

var (
	logDirOnce sync.Once
	logDirPath string
)

// chooseLogDir prefers app/logs when it can be written, else fallback.
func chooseLogDir(app, fallback string) string {
	if app != "" {
		dir := filepath.Join(app, "logs")
		if writable(dir) {
			return dir
		}
	}
	return fallback
}

// writable reports whether files can be created in dir, creating it if
// needed.
func writable(dir string) bool {
	if os.MkdirAll(dir, 0o755) != nil {
		return false
	}
	f, err := os.CreateTemp(dir, ".write-test-*")
	if err != nil {
		return false
	}
	name := f.Name()
	f.Close()
	os.Remove(name)
	return true
}

// appDir is the folder dreambridge's executable is in, or "".
func appDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return ""
	}
	return filepath.Dir(exe)
}

func cacheLogDir() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "dreambridge")
}

// openLogFile creates a new log file for this run, named by its start time,
// and deletes the oldest ones so that keepLogs remain. Earlier runs' logs
// survive a restart, which is when they are needed after a crash.
func openLogFile(now time.Time) (*os.File, string, error) {
	dir := logDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, "", err
	}
	// A new file for each run, even for two starts in the same second. The
	// number follows the highest in use, never a gap left by pruning, so the
	// newest log always sorts last and is never pruned.
	name := "dreambridge-" + now.Format("20060102-150405")
	start := 1
	if same, _ := filepath.Glob(filepath.Join(dir, name+"*.log")); len(same) > 0 {
		start = 2
		for _, p := range same {
			var n int
			if _, err := fmt.Sscanf(filepath.Base(p), name+"-%d.log", &n); err == nil && n >= start {
				start = n + 1
			}
		}
	}
	var f *os.File
	var path string
	for n := start; ; n++ {
		path = filepath.Join(dir, name+".log")
		if n > 1 {
			path = filepath.Join(dir, fmt.Sprintf("%s-%d.log", name, n))
		}
		var err error
		f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrExist) || n >= start+100 {
			return nil, "", err
		}
	}
	pruneLogs(dir, keepLogs)
	return f, path, nil
}

// previousLog returns the newest run log other than current, or "".
func previousLog(current string) string {
	logs := diag.RunLogs(logDir())
	for i := len(logs) - 1; i >= 0; i-- {
		if logs[i] != current {
			return logs[i]
		}
	}
	return ""
}

// pruneLogs deletes all but the newest keep run logs in dir. The names sort
// by time, so the oldest come first.
func pruneLogs(dir string, keep int) {
	matches := diag.RunLogs(dir)
	for i := 0; i < len(matches)-keep; i++ {
		_ = os.Remove(matches[i])
	}
}

// shortTime prints log times as 15:04:05, which fits the log pane.
func shortTime(groups []string, a slog.Attr) slog.Attr {
	if a.Key == slog.TimeKey && len(groups) == 0 {
		return slog.String("time", a.Value.Time().Format("15:04:05"))
	}
	return a
}

// gpuMemory reads the default GPU's memory for the picker's fit marks, or
// is nil when the user's own sd-server arguments choose the backend: then
// the marks could be for a device that does not run the model.
func gpuMemory(sdArgs []string) func() (string, uint64) {
	if customBackend(sdArgs) {
		return nil
	}
	return sysstat.ModelMemory
}

// keepsPicker are flags that change no model setting, so the terminal UI
// still opens the model picker with them.
var keepsPicker = map[string]bool{"save-images": true, "no-mouse": true, "reset-settings": true}

// choosesModel reports whether the flags or sd-server arguments say what to
// start, so the model picker is skipped.
func choosesModel(c config) bool {
	if len(c.sdArgs) > 0 {
		return true
	}
	for name := range c.set {
		if !keepsPicker[name] {
			return true
		}
	}
	return false
}

// modeFlagSet reports whether a GPU mode flag was given for this run.
func modeFlagSet(c config) bool { return c.set["safe"] || c.set["cpu-only"] || c.set["igpu"] }

// crashMode is the GPU mode for a run after one that ended abruptly: safe
// mode, whatever the saved settings say, since the saved mode may be what
// crashed the computer, unless a flag gives a mode or the mode is already
// CPU only, which uses no GPU at all. The saved setting is not changed.
func crashMode(c config) (tui.GPUMode, bool) {
	if modeFlagSet(c) || c.mode == tui.ModeCPU || c.mode == tui.ModeSafe {
		return c.mode, false
	}
	return tui.ModeSafe, true
}

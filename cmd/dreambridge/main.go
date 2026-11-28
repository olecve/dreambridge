// Command dreambridge serves the Local Dream HTTP API on a desktop machine and
// forwards the work to an image generation engine.
//
// Engines:
//
//	fake      no model needed; draws test patterns (for client testing)
//	sdserver  stable-diffusion.cpp's sd-server (Metal on macOS, Vulkan on Windows)
//
// Examples:
//
//	dreambridge                         setup menu, then the dashboard
//	dreambridge -model model.gguf       sd-server with this model
//	dreambridge -engine fake            test images, no model
//	dreambridge -engine sdserver -sd-url http://127.0.0.1:1234   use a running sd-server
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/olecve/dreambridge/internal/engine"
	"github.com/olecve/dreambridge/internal/server"
	"github.com/olecve/dreambridge/internal/tui"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

type config struct {
	engine      string
	host        string
	localOnly   bool
	port        int
	controlPort int
	plain       bool

	fakeStepDelay time.Duration

	model       string // model file for sd-server (-model)
	sdURL       string
	sdServerBin string
	sdArgs      []string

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

func parseFlags() config {
	c := config{set: map[string]bool{}}
	flag.StringVar(&c.engine, "engine", "fake", "engine: fake or sdserver (default sdserver when -model is given)")
	flag.StringVar(&c.model, "model", "", "model file for sd-server; starts sd-server automatically")
	flag.BoolVar(&c.localOnly, "local-only", false, "listen on 127.0.0.1 only, so other devices cannot connect")
	flag.StringVar(&c.host, "host", "", "address to listen on (default: all interfaces, like Local Dream's host mode)")
	flag.Bool("listen-all", false, "deprecated: listening on all interfaces is now the default")
	flag.IntVar(&c.port, "port", 8081, "generation port (/generate, /health, /tokenize, /upscale)")
	flag.IntVar(&c.controlPort, "control-port", 8808, "host-mode control port (/info, /models, /select, /status, /stop); 0 disables it")
	flag.BoolVar(&c.plain, "plain", false, "plain log output instead of the dashboard")
	flag.DurationVar(&c.fakeStepDelay, "fake-step-delay", 100*time.Millisecond, "fake engine: time per step")
	flag.StringVar(&c.sdURL, "sd-url", "http://127.0.0.1:1234", "sdserver engine: sd-server address")
	flag.StringVar(&c.sdServerBin, "sd-server-bin", "", "sdserver engine: sd-server binary to start (default: found next to dreambridge); arguments after -- are passed to it")
	flag.StringVar(&c.modelID, "model-id", "", "model id in the /models catalog (default: model file name)")
	flag.StringVar(&c.modelName, "model-name", "", "model name in the /models catalog (default: model id)")
	flag.IntVar(&c.modelSize, "model-size", 512, "model's native generation size in the catalog")
	flag.BoolVar(&c.isSDXL, "sdxl", false, "mark the model as SDXL in the catalog")
	flag.IntVar(&c.steps, "default-steps", 20, "default steps in the catalog")
	flag.Float64Var(&c.cfg, "default-cfg", 7, "default CFG in the catalog")
	flag.StringVar(&c.scheduler, "default-scheduler", "dpm", "default scheduler in the catalog (Local Dream name)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: %s [flags] [-- sd-server args]\n\nWith no flags in a terminal, a setup menu asks which model to use.\n\n", filepath.Base(os.Args[0]))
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
	useTUI := !cfg.plain && tui.Supported(os.Stdout)
	// The setup menu runs when dreambridge is started with nothing to go on,
	// for example by double-clicking it.
	interactive := useTUI && tui.IsTerminal(os.Stdin) && len(cfg.set) == 0 && len(cfg.sdArgs) == 0
	if interactive {
		dirs := modelDirs()
		dlDir := downloadDir(dirs)
		choice, err := tui.RunSetup(os.Stdin, os.Stdout, tui.SetupOptions{
			SDServer:    findSDServer(),
			ModelDirs:   dirs,
			DownloadDir: dlDir,
			Download:    downloadInto(dlDir),
		})
		if errors.Is(err, tui.ErrQuit) {
			return 0
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "setup:", err)
			return 1
		}
		if choice.Fake {
			cfg.engine = "fake"
		} else {
			cfg.model = choice.ModelPath
		}
	}
	if err := finishConfig(&cfg); err != nil {
		fmt.Fprintln(os.Stderr, "dreambridge:", err)
		return 2
	}

	// Logging: the dashboard owns the screen, so logs go to its log panel
	// and to a file; in plain mode they go to stderr.
	var logOut io.Writer = os.Stderr
	var state *tui.State
	logPath := ""
	if useTUI {
		state = tui.NewState()
		logOut = state
		if f, path, err := openLogFile(); err == nil {
			defer f.Close()
			logOut, logPath = io.MultiWriter(state, f), path
		}
	}
	log := slog.New(slog.NewTextHandler(logOut, &slog.HandlerOptions{ReplaceAttr: shortTime}))

	err := serve(cfg, log, logOut, state, logPath)
	if err != nil {
		log.Error("exiting", "err", err)
		if state != nil {
			// The dashboard is gone; show the end of the log on the normal screen.
			fmt.Fprintln(os.Stderr, "dreambridge stopped with an error:", err)
			fmt.Fprintln(os.Stderr, "\nLast log lines:")
			for _, l := range state.LastLogs(15) {
				fmt.Fprintln(os.Stderr, "  "+l)
			}
			if logPath != "" {
				fmt.Fprintln(os.Stderr, "\nFull log:", logPath)
			}
		}
		if interactive {
			// Keep a double-clicked console window open long enough to read.
			fmt.Fprint(os.Stderr, "\nPress Enter to close.")
			bufio.NewReader(os.Stdin).ReadString('\n')
		}
		return 1
	}
	return 0
}

// finishConfig fills in defaults that depend on other settings.
func finishConfig(c *config) error {
	if c.model != "" && !c.set["engine"] {
		c.engine = "sdserver"
	}
	if c.engine == "sdserver" && c.model != "" && c.sdServerBin == "" {
		if c.sdServerBin = findSDServer(); c.sdServerBin == "" {
			return errors.New(`sd-server not found: put the stable-diffusion.cpp files in a "sdcpp" folder next to dreambridge, or pass -sd-server-bin`)
		}
	}
	if c.engine != "fake" && c.engine != "sdserver" {
		return fmt.Errorf("unknown engine %q (want fake or sdserver)", c.engine)
	}
	if c.localOnly {
		c.host = "127.0.0.1"
	}

	// Catalog entry shown by /models.
	if c.modelID == "" {
		c.modelID = c.engine
		if c.model != "" {
			c.modelID = strings.TrimSuffix(filepath.Base(c.model), filepath.Ext(c.model))
		}
	}
	if c.modelName == "" {
		c.modelName = c.modelID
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
	// "sdxl", "sd_xl_base", "cyberrealisticXL"... but not "sdxs".
	if strings.Contains(name, "xl") && !c.set["sdxl"] && !c.set["model-size"] {
		c.isSDXL, c.modelSize = true, 1024
	}
	return nil
}

func serve(cfg config, log *slog.Logger, logOut io.Writer, state *tui.State, logPath string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var eng engine.Engine
	var upscalers []server.Upscaler
	var proc *child // sd-server started by us, if any
	switch cfg.engine {
	case "fake":
		eng = &engine.Fake{StepDelay: cfg.fakeStepDelay}
		upscalers = []server.Upscaler{{ID: "fake-4x", Path: "fake-4x"}}
	case "sdserver":
		sd := &engine.SDServer{BaseURL: cfg.sdURL}
		eng = sd
		if cfg.sdServerBin != "" {
			var err error
			if proc, err = startSDServer(cfg, logOut, log); err != nil {
				return err
			}
			defer proc.stop(log)
			// Serve right away; /health answers 503 until a model is loaded.
			go waitHealthy(ctx, sd, proc, log)
		} else if err := sd.Health(ctx); err != nil {
			// Not fatal: sd-server may be started later. /health reports it.
			log.Warn("sd-server is not ready yet", "err", err)
		}
	}

	var events server.Events
	if state != nil {
		events = state
	}
	gen := &server.Generation{Engine: eng, Log: log, Events: events}
	servers := []*http.Server{{Addr: net.JoinHostPort(cfg.host, fmt.Sprint(cfg.port)), Handler: gen.Handler()}}
	if cfg.controlPort != 0 {
		device, _ := os.Hostname()
		ctl := &server.Control{
			Engine: eng,
			Model: server.Model{
				ID: cfg.modelID, Name: cfg.modelName, Description: "served by dreambridge (" + eng.Name() + ")",
				IsSDXL: cfg.isSDXL, GenerationSize: cfg.modelSize,
				Steps: cfg.steps, CFG: cfg.cfg, Scheduler: cfg.scheduler,
			},
			Upscalers: upscalers,
			Device:    device,
			Version:   "dreambridge " + version,
			Log:       log,
			Events:    events,
		}
		servers = append(servers, &http.Server{Addr: net.JoinHostPort(cfg.host, fmt.Sprint(cfg.controlPort)), Handler: ctl.Handler()})
	}

	errc := make(chan error, len(servers))
	for _, s := range servers {
		ln, err := net.Listen("tcp", s.Addr)
		if err != nil {
			return fmt.Errorf("%w (is another dreambridge or Local Dream backend running?)", err)
		}
		log.Info("listening", "addr", s.Addr, "engine", eng.Name())
		go func() { errc <- s.Serve(ln) }()
	}
	addrs := tui.LANAddrs()
	if cfg.localOnly || (cfg.host != "" && cfg.host != "0.0.0.0") {
		addrs = nil
	}
	for _, a := range append(addrs, "localhost") {
		log.Info("connect to", "control", fmt.Sprintf("http://%s:%d", a, cfg.controlPort), "generation", fmt.Sprintf("http://%s:%d", a, cfg.port))
	}

	if state != nil {
		model := cfg.modelName
		if cfg.model != "" {
			model = filepath.Base(cfg.model) // the full path is in the log
		}
		dash := &tui.Dashboard{
			Out:    os.Stdout,
			State:  state,
			Health: eng.Health,
			Info: tui.Info{
				Version: version, Engine: eng.Name(), Model: model,
				ControlPort: cfg.controlPort, GenPort: cfg.port,
				LocalOnly: cfg.localOnly, Addrs: addrs, LogPath: logPath,
			},
		}
		dash.Start()
		defer dash.Stop()
	}

	var procExited <-chan struct{} // nil, so never ready, without a child
	if proc != nil {
		procExited = proc.exited
	}
	var runErr error
	select {
	case <-ctx.Done():
		log.Info("shutting down")
	case <-procExited:
		runErr = fmt.Errorf("sd-server exited: %v", proc.err)
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			runErr = err
		}
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(shutdownCtx)
	}
	return runErr
}

// openLogFile creates the log file for this run in the user's cache folder.
func openLogFile() (*os.File, string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	dir = filepath.Join(dir, "dreambridge")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, "", err
	}
	path := filepath.Join(dir, "dreambridge.log")
	f, err := os.Create(path)
	return f, path, err
}

// shortTime prints log times as 15:04:05, which fits the dashboard.
func shortTime(groups []string, a slog.Attr) slog.Attr {
	if a.Key == slog.TimeKey && len(groups) == 0 {
		return slog.String("time", a.Value.Time().Format("15:04:05"))
	}
	return a
}

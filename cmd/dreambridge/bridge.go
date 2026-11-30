package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/olecve/dreambridge/internal/diag"
	"github.com/olecve/dreambridge/internal/engine"
	"github.com/olecve/dreambridge/internal/modelinfo"
	"github.com/olecve/dreambridge/internal/selftest"
	"github.com/olecve/dreambridge/internal/server"
	"github.com/olecve/dreambridge/internal/tui"
)

// bridge owns the two HTTP ports and the engine behind them. The ports stay
// open for the whole run; Use swaps the model (and the sd-server process)
// behind them, so clients do not have to reconnect.
type bridge struct {
	base       config
	log        *slog.Logger
	logOut     io.Writer // sd-server output goes here too
	logPath    string
	outputsDir string

	sw  *engine.Switch
	gen *server.Generation

	failures *diag.Recorder
	tail     *diag.Tail   // sd-server's last output lines, for failures
	loraLog  *loraWatcher // sd-server's reports on the LoRAs it applied
	ctl      *server.Control
	servers  []*http.Server
	// serveErr gets the first error of an HTTP server.
	serveErr chan error
	// childErr gets an error when the sd-server we started exits by itself,
	// which ends plain mode. Not after a client switched models: then the
	// client reads the error from /status and can pick another model.
	childErr chan error
	// stopMonitor ends the monitor loop at Close; monitorDone is closed
	// when it has ended.
	stopMonitor context.CancelFunc
	monitorDone chan struct{}

	// useMu serializes Use and Close. mu guards proc and cur and is only held
	// briefly, so Status never waits for a process to stop.
	useMu     sync.Mutex
	mu        sync.Mutex
	proc      *child
	cur       config      // settings of the model in use
	choice    *tui.Choice // the model in use, for restarts
	mode      tui.GPUMode // GPU mode for the next start
	igpu      gpuDevice   // the integrated GPU, once detected
	igpuOnce  sync.Once
	igpuBusy  bool     // DetectIGPU is looking
	listening []string // bound addresses, set by Listen
	// dirs are the models folders, for the control port's model list.
	dirs func() []string
	// addrsList caches LANAddrs for addrsTTL; lanAddrs is LANAddrs, which
	// tests replace.
	addrsMu   sync.Mutex
	addrsList []string
	addrsAt   time.Time
	lanAddrs  func() []string
	// clientSwitched is set once a control port client switched models.
	clientSwitched bool
	// closed is set by Close, under useMu; Use then starts nothing.
	closed bool
	// loras are the LoRAs chosen in the terminal UI, for every generation.
	loras []tui.LoRA
	// settingsFile is where the user's choices are saved ("" saves
	// nothing); savedMode is the GPU mode the user chose, which a run may
	// override (a flag, safe mode after a crash) without it being saved.
	settingsFile string
	savedMode    tui.GPUMode
	lastModel    string
	saveMu       sync.Mutex // one settings save at a time
	// skippedLoRAs records LoRA and model family pairs already logged as
	// not applied, so the warning is not repeated every generation.
	skippedLoRAs map[string]bool
}

func newBridge(base config, log *slog.Logger, logOut io.Writer, logPath string, events server.Events) *bridge {
	r := &bridge{
		base: base, log: log, logOut: logOut, logPath: logPath,
		outputsDir: outputsDir(),
		sw:         &engine.Switch{},
		serveErr:   make(chan error, 2),
		childErr:   make(chan error, 1),
		failures:   &diag.Recorder{},
		tail:       diag.NewTail(30),
		loraLog:    &loraWatcher{},
		dirs:       modelDirs,
		lanAddrs:   tui.LANAddrs,
	}
	events = &failureEvents{Events: eventsOrNoop(events), b: r}
	r.gen = &server.Generation{Engine: r.sw, Log: log, Events: events, FixedCanvas: r.isSDXL, Profile: r.profile}
	if base.saveImages {
		r.gen.Keep, r.gen.KeepUpscale = r.keepImage, r.keepUpscale
	}
	r.servers = []*http.Server{{Addr: net.JoinHostPort(base.host, fmt.Sprint(base.port)), Handler: r.gen.Handler()}}
	if base.controlPort != 0 {
		device, _ := os.Hostname()
		r.ctl = &server.Control{
			Engine: r.sw, Device: device, Version: "dreambridge " + version, Log: log, Events: events,
			Others: r.otherModels, SwitchTo: r.switchTo,
		}
		r.servers = append(r.servers, &http.Server{Addr: net.JoinHostPort(base.host, fmt.Sprint(base.controlPort)), Handler: r.ctl.Handler()})
	}
	return r
}

// StartMonitor logs hardware readings regularly until Close.
func (r *bridge) StartMonitor() { r.startMonitor(monitorBusyEvery, monitorIdleEvery) }

func (r *bridge) startMonitor(busyEvery, idleEvery time.Duration) {
	ctx, cancel := context.WithCancel(context.Background())
	r.stopMonitor, r.monitorDone = cancel, make(chan struct{})
	go r.monitor(ctx, busyEvery, idleEvery)
}

// Listen opens both ports.
func (r *bridge) Listen() error {
	for _, s := range r.servers {
		ln, err := net.Listen("tcp", s.Addr)
		if err != nil {
			return fmt.Errorf("%w (is another dreambridge or Local Dream backend running?)", err)
		}
		r.log.Info("listening", "addr", ln.Addr().String())
		r.mu.Lock()
		r.listening = append(r.listening, listenLabel(ln.Addr()))
		r.mu.Unlock()
		go func() {
			if err := s.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				r.serveErr <- err
			}
		}()
	}
	for _, a := range r.hosts() {
		attrs := []any{"generation", fmt.Sprintf("http://%s:%d", a, r.base.port)}
		if r.base.controlPort != 0 {
			attrs = append([]any{"control", fmt.Sprintf("http://%s:%d", a, r.base.controlPort)}, attrs...)
		}
		r.log.Info("connect to", attrs...)
	}
	return nil
}

var errShuttingDown = errors.New("dreambridge is shutting down")

// Use switches to a model: the fake engine, a model file for sd-server, or
// an already running sd-server (External).
func (r *bridge) Use(choice tui.Choice) error {
	r.mu.Lock()
	base := r.base
	base.mode = r.mode
	closed := r.closed
	r.mu.Unlock()
	if closed { // before the integrated GPU probe, which runs sd-server
		return errShuttingDown
	}
	c := withModel(base, choice)
	if c.engine == "sdserver" && c.model != "" && c.sdServerBin == "" {
		if c.sdServerBin = findSDServer(); c.sdServerBin == "" {
			return errSDServerNotFound
		}
	}
	if c.mode == tui.ModeIGPU && c.engine == "sdserver" && c.model != "" {
		dev, err := integratedGPU(c.sdServerBin)
		if err != nil {
			r.record(diag.KindStart, err, c.model)
			return err
		}
		c.igpuBackend = dev.Backend
		r.mu.Lock()
		r.igpu = dev // names it on the dashboard
		r.mu.Unlock()
		r.log.Info("using the integrated GPU", "device", dev.Name, "backend", dev.Backend)
	}

	r.useMu.Lock()
	defer r.useMu.Unlock()
	// A client's switch can wait here while dreambridge shuts down; it must
	// not start an sd-server that nothing would stop.
	r.mu.Lock()
	closed = r.closed
	r.mu.Unlock()
	if closed {
		return errShuttingDown
	}

	// Stop the running generation and hold new ones while the model changes.
	resume := r.gen.Pause()
	defer resume()

	// Stop the old sd-server without holding mu: it can take seconds.
	r.mu.Lock()
	old := r.proc
	r.proc = nil
	r.mu.Unlock()
	if old != nil {
		r.sw.Set(nil, engine.NotReady("switching models"))
		old.stop(r.log)
	}
	// LoRA results belong to the sd-server that reported them: the next
	// engine, fake or external included, starts without any.
	r.loraLog.reset()

	var upscalers []server.Upscaler
	switch c.engine {
	case "fake":
		r.sw.Set(&engine.Fake{StepDelay: c.fakeStepDelay}, nil)
		upscalers = []server.Upscaler{{ID: "fake-4x", Path: "fake-4x"}}
	case "sdserver":
		if c.sdServerBin != "" && c.model != "" {
			// Our health checks must only ever reach our own sd-server.
			sdURL, busy, err := freeSDURL(c.sdURL)
			if err != nil {
				r.sw.Set(nil, err)
				r.record(diag.KindStart, err, c.model)
				return err
			}
			if busy {
				r.log.Warn("the sd-server port is in use, maybe by an old sd-server that did not exit; it may still hold GPU memory",
					"busy", c.sdURL, "using", sdURL)
			}
			c.sdURL = sdURL
		}
		sd := &engine.SDServer{BaseURL: c.sdURL}
		if c.model != "" {
			c.family, c.familySure = tui.ModelFamilyOf(c.model), tui.ModelFamilySure(c.model)
		}
		if c.sdServerBin != "" && c.model != "" {
			if dir := r.loraFolder(); dir != "" {
				c.loraDir = dir
				family := c.familySure
				sd.LoRAs = r.loraSender(dir, family)
			}
			// Upscaling needs our own sd-server, started over the files.
			for _, f := range tui.FindUpscalers(r.dirs()) {
				c.upscalers = append(c.upscalers, f.Path)
			}
			if len(c.upscalers) > 0 {
				// Clients send path back in an HTTP header, which the Local
				// Dream app allows only in ASCII; a token stands in for the
				// file, whose folders may have other letters.
				files := map[string]string{} // token: file
				ids := uniqueNames(c.upscalers)
				for i, p := range c.upscalers {
					token := upscalerToken(p)
					files[token] = p
					upscalers = append(upscalers, server.Upscaler{ID: ids[i], Path: token})
				}
				sd.UpscalerFile = func(token string) (string, bool) {
					f, ok := files[token]
					return f, ok
				}
				sd.UpscalerBackend = upscalerBackend(c)
			}
			r.tail.Reset()
			proc, err := startSDServer(c, io.MultiWriter(r.logOut, r.tail, r.loraLog), r.log)
			if err != nil {
				r.sw.Set(nil, err)
				r.record(diag.KindStart, err, c.model)
				return err
			}
			// Publish the process, its settings and its engine together, and
			// only then watch it: a child that exits at once must not have its
			// crash overwritten by a "ready" engine pointing at a dead port.
			r.mu.Lock()
			r.proc, r.cur = proc, c
			r.sw.Set(sd, nil)
			r.mu.Unlock()
			go r.watch(proc)
			go waitHealthy(context.Background(), sd, proc, r.log)
		} else {
			r.sw.Set(sd, nil)
		}
	}
	if r.ctl != nil {
		r.ctl.SetModel(controlModel(c), upscalers)
	}
	r.mu.Lock()
	r.cur = c
	r.choice = &choice
	last := choice.ModelPath
	if abs, err := filepath.Abs(last); err == nil && last != "" {
		last = abs // a relative -model path means nothing from another folder
	}
	remember := last != "" && last != r.lastModel
	if remember {
		r.lastModel = last // the picker starts on it next time
	}
	r.mu.Unlock()
	if remember {
		r.saveSettings()
	}
	// Keep the run marker current, so an abrupt end names the model.
	if m, ok := readMarker(); ok && m.PID == os.Getpid() {
		m.Model, m.Mode = c.model, string(c.mode)
		writeMarker(m)
	}
	r.log.Info("model in use", "engine", c.engine, "model", c.model, "mode", c.mode, "gpu", gpuInUse(c))
	return nil
}

// watch reports an sd-server that exits by itself.
func (r *bridge) watch(proc *child) {
	<-proc.exited
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.proc != proc {
		return // stopped on purpose
	}
	err := fmt.Errorf("sd-server exited: %v", proc.err)
	r.sw.Set(nil, err)
	r.record(diag.KindCrash, err, r.cur.model)
	r.proc = nil
	if r.clientSwitched {
		return
	}
	select {
	case r.childErr <- err:
	default:
	}
}

func (r *bridge) Health(ctx context.Context) error { return r.sw.Health(ctx) }

// record adds a failure and logs it with its hint, so plain mode shows the
// cause too. Failures of sd-server and generations include sd-server's
// latest output; others (downloads) do not, so they cannot borrow a hint
// from unrelated sd-server lines.
func (r *bridge) record(kind diag.Kind, err error, model string) diag.Failure {
	var output []string
	if kind == diag.KindStart || kind == diag.KindCrash || kind == diag.KindGenerate || kind == diag.KindUpscale {
		output = r.tail.Lines()
	}
	return r.recordWith(kind, err, model, output)
}

// recordWith adds a failure with the given sd-server output, which may be
// nil for a failure sd-server had no part in.
func (r *bridge) recordWith(kind diag.Kind, err error, model string, output []string) diag.Failure {
	f := diag.Failure{Kind: kind, Error: err.Error(), Output: output}
	if model != "" {
		f.Model = filepath.Base(model)
	}
	f = r.failures.Add(f)
	r.log.Error("failure", "kind", kind, "err", err, "hint", f.Hint)
	return f
}

// Report writes a diagnostics report into the outputs folder: the system,
// sd-server, the model and its settings, the network, failures and the end
// of this run's log, plus extra sections from the UI.
func (r *bridge) Report(ctx context.Context, extra []diag.Section) (string, error) {
	r.mu.Lock()
	c := r.cur
	r.mu.Unlock()
	st := r.Status()
	model := []string{"engine: " + c.engine}
	if c.model != "" {
		size := "?"
		if fi, err := os.Stat(c.model); err == nil {
			size = fmt.Sprintf("%.2f GB", float64(fi.Size())/(1<<30))
		}
		model = append(model, "file: "+c.model+" ("+size+")")
	}
	model = append(model,
		fmt.Sprintf("catalog: id %s, size %d, sdxl %v, default steps %d, cfg %g, scheduler %s", c.modelID, c.modelSize, c.isSDXL, c.steps, c.cfg, c.scheduler),
		"sd-server url: "+c.sdURL,
		fmt.Sprintf("gpu mode: %s (next start: %s)", c.mode, r.Mode()))
	if len(c.sdArgs) > 0 {
		model = append(model, "sd-server extra arguments: "+strings.Join(c.sdArgs, " "))
	}
	health := "ready"
	if err := r.Health(ctx); err != nil {
		health = err.Error()
	}
	saved := "off (-save-images=false)"
	if r.gen.Keep != nil {
		saved = r.imagesDir()
	}
	family := string(c.family)
	if family == "" {
		family = "unknown"
	}
	model = append(model, "model family: "+family, "saved images: "+saved, "loras: "+reportLoRAs(r.LoRAs(), c, r.loraLog.Results(c.loraDir)), "settings: "+r.settingsSummary())
	network := []string{
		"connect to: " + strings.Join(st.Hosts, ", "),
		"listening on: " + strings.Join(st.Listening, ", "),
		fmt.Sprintf("generation port %d, control port %d, local only %v", st.GenPort, st.ControlPort, st.LocalOnly),
	}
	if r.ctl != nil {
		var ids []string
		for _, m := range r.otherModels() {
			ids = append(ids, m.ID)
		}
		network = append(network, fmt.Sprintf("models clients can switch to: %d %v", len(ids), ids))
	}
	bin := c.sdServerBin
	if bin == "" {
		bin = findSDServer()
	}
	sections := append([]diag.Section{
		{Title: "Model", Lines: append(model, "health: "+health)},
		{Title: "Network", Lines: network},
	}, extra...)
	if r.logPath != "" {
		sections = append(sections, diag.AnalyzeLogs(filepath.Dir(r.logPath), r.logPath).Section())
	}
	return diag.WriteReport(ctx, r.outputsDir, diag.ReportInput{
		Version: version, SDServer: bin, Sections: sections, Failures: r.Failures(), LogPath: r.logPath,
		PrevLogPath: previousLog(r.logPath),
	})
}

// SetMode sets the GPU mode for the next model start.
// It is the user's choice, so it is saved for the next run.
func (r *bridge) SetMode(m tui.GPUMode) {
	r.mu.Lock()
	r.mode, r.savedMode = m, m
	r.mu.Unlock()
	r.log.Info("gpu mode", "mode", m)
	r.saveSettings()
}

// initMode sets the GPU mode a run starts with (from a flag, the saved
// settings, or safe mode after a crash), without saving it.
func (r *bridge) initMode(m tui.GPUMode) {
	r.mu.Lock()
	r.mode = m
	r.mu.Unlock()
	r.log.Info("gpu mode", "mode", m)
}

// restore applies saved settings at startup: the LoRAs and the last model.
// The GPU mode is decided by the caller, with flags and crashes in mind.
func (r *bridge) restore(path string, s settings) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.settingsFile, r.savedMode, r.lastModel = path, s.Mode, s.LastModel
	r.loras = nil
	for _, l := range s.LoRAs {
		r.loras = append(r.loras, tui.LoRA{Rel: l.Rel, Weight: l.Weight})
	}
}

// saveSettings writes the user's current choices, if there is a settings
// file. A failure is logged and returned: the choices still apply to this
// run.
func (r *bridge) saveSettings() error {
	// One save at a time, snapshot and write together: otherwise a save
	// that took its snapshot first could finish last and put older choices
	// back over newer ones.
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	r.mu.Lock()
	path := r.settingsFile
	s := settings{Mode: r.savedMode, LastModel: r.lastModel}
	for _, l := range r.loras {
		s.LoRAs = append(s.LoRAs, savedLoRA{Rel: l.Rel, Weight: l.Weight})
	}
	r.mu.Unlock()
	if path == "" {
		return nil
	}
	if err := saveSettings(path, s); err != nil {
		r.log.Warn("cannot save settings", "path", path, "err", err)
		return err
	}
	return nil
}

// Mode is the GPU mode for the next start.
func (r *bridge) Mode() tui.GPUMode {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.mode == "" {
		return tui.ModeNormal
	}
	return r.mode
}

// DetectIGPU finds the integrated GPU in the background, once, so the UI can
// offer its mode. Without sd-server or an integrated GPU, it is not offered.
func (r *bridge) DetectIGPU() {
	r.igpuOnce.Do(func() {
		r.mu.Lock()
		r.igpuBusy = true
		r.mu.Unlock()
		go func() {
			r.detectIGPU()
			r.mu.Lock()
			r.igpuBusy = false
			r.mu.Unlock()
		}()
	})
}

func (r *bridge) detectIGPU() {
	bin := r.base.sdServerBin
	if bin == "" {
		bin = findSDServer()
	}
	if bin == "" {
		return
	}
	dev, err := integratedGPU(bin)
	if err != nil {
		r.log.Info("integrated GPU mode not available", "reason", err)
		return
	}
	r.mu.Lock()
	r.igpu = dev
	r.mu.Unlock()
	r.log.Info("integrated GPU found", "device", dev.Name, "backend", dev.Backend)
}

// Restart starts the model in use again, for example to apply a new mode.
func (r *bridge) Restart() error {
	r.mu.Lock()
	choice := r.choice
	r.mu.Unlock()
	if choice == nil {
		return errors.New("no model is running")
	}
	return r.Use(*choice)
}

// Failures returns recent failures, oldest first.
func (r *bridge) Failures() []diag.Failure { return r.failures.List() }

// RecordFailure adds a failure seen outside the bridge, such as a download.
func (r *bridge) RecordFailure(kind diag.Kind, err error) {
	r.record(kind, err, "")
}

// failureEvents records failed generations and logs each new device, then
// passes every event on.
type failureEvents struct {
	server.Events
	b    *bridge
	mu   sync.Mutex
	seen map[string]bool
}

func (e *failureEvents) Request(r server.RequestInfo) {
	e.Events.Request(r)
	if r.RemoteIP == "::1" || strings.HasPrefix(r.RemoteIP, "127.") {
		return
	}
	e.mu.Lock()
	first := !e.seen[r.RemoteIP]
	if e.seen == nil {
		e.seen = map[string]bool{}
	}
	e.seen[r.RemoteIP] = true
	e.mu.Unlock()
	if first {
		e.b.log.Info("new device connected", "ip", r.RemoteIP, "path", r.Path)
	}
}

func (e *failureEvents) GenerateStart(prompt string, width, height, steps int) {
	generating.Add(1)
	e.Events.GenerateStart(prompt, width, height, steps)
}

// UpscaleFailed records a failed upscale with sd-server's output, which
// often says why, such as an upscaler it cannot load.
func (e *failureEvents) UpscaleFailed(id string, err error) {
	e.b.mu.Lock()
	model := e.b.cur.model
	e.b.mu.Unlock()
	err = fmt.Errorf("upscale %s: %w", id, err)
	if errors.Is(err, engine.ErrUpscaleRequest) {
		// Refused before sd-server saw it: its output is about something
		// else and could lend a wrong hint.
		e.b.recordWith(diag.KindUpscale, err, model, nil)
		return
	}
	e.b.record(diag.KindUpscale, err, model)
}

func (e *failureEvents) GenerateDone(t server.Timing, err error) {
	generating.Add(-1)
	e.Events.GenerateDone(t, err)
	if err == nil || errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "client disconnected") {
		return // a client hanging up is not a failure
	}
	e.b.mu.Lock()
	model := e.b.cur.model
	e.b.mu.Unlock()
	e.b.record(diag.KindGenerate, err, model)
}

func eventsOrNoop(e server.Events) server.Events {
	if e == nil {
		return server.NoEvents{}
	}
	return e
}

// profile describes the model in use, for settings warnings.
func (r *bridge) profile() server.ModelProfile {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur.engine != "sdserver" {
		return server.ModelProfile{} // the fake engine takes any settings
	}
	return server.ModelProfile{
		OneStep:    strings.Contains(strings.ToLower(filepath.Base(r.cur.model)), "sdxs"),
		NativeSize: r.cur.modelSize,
	}
}

// isSDXL reports whether the model in use is SDXL.
func (r *bridge) isSDXL() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cur.isSDXL
}

// SelfTest generates one image through our own /generate endpoint.
func (r *bridge) SelfTest(ctx context.Context) (selftest.Result, error) {
	r.mu.Lock()
	c := r.cur
	r.mu.Unlock()
	return selftest.Run(ctx, selftest.Options{
		BaseURL: fmt.Sprintf("http://127.0.0.1:%d", r.base.port),
		OutDir:  r.outputsDir,
		Steps:   c.steps, CFG: c.cfg, Width: c.modelSize, Height: c.modelSize,
		Scheduler: c.scheduler,
	})
}

// Status describes the bridge for the dashboard.
func (r *bridge) Status() tui.Status {
	r.mu.Lock()
	c := r.cur
	igpuName, igpuBusy := r.igpu.Name, r.igpuBusy
	listening := append([]string(nil), r.listening...)
	pid := 0
	if r.proc != nil && r.proc.cmd.Process != nil {
		pid = r.proc.cmd.Process.Pid
	}
	r.mu.Unlock()
	model := c.modelName
	if c.model != "" {
		model = filepath.Base(c.model)
	}
	return tui.Status{
		Engine: r.sw.Name(), Model: model,
		ControlPort: r.base.controlPort, GenPort: r.base.port,
		LocalOnly: r.base.localOnly, Addrs: r.addrs(),
		LogPath: r.logPath, OutputsDir: r.outputsDir, PID: pid,
		Hosts: r.hosts(), Listening: listening,
		Mode: modeOr(c.mode), ModeNext: r.Mode(), IGPU: igpuName, IGPUPending: igpuBusy,
		LoRADir: c.loraDir, ModelFamily: c.family, ModelFamilySure: c.familySure,
		LoRAResults: r.loraLog.Results(c.loraDir),
	}
}

// WaitReady waits until the engine answers its health check.
func (r *bridge) WaitReady(ctx context.Context, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var last error
	for {
		if last = r.Health(ctx); last == nil {
			return nil
		}
		select {
		case err := <-r.childErr:
			return err
		case <-ctx.Done():
			return fmt.Errorf("not ready after %s: %v", timeout, last)
		case <-tick.C:
		}
	}
}

// Close stops sd-server and the HTTP servers.
func (r *bridge) Close() {
	if r.stopMonitor != nil {
		r.stopMonitor()
		<-r.monitorDone
		r.stopMonitor = nil
	}
	r.useMu.Lock()
	defer r.useMu.Unlock()
	r.mu.Lock()
	old := r.proc
	r.proc = nil
	r.closed = true
	r.mu.Unlock()
	if old != nil {
		old.stop(r.log)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, s := range r.servers {
		_ = s.Shutdown(ctx)
	}
	// The ports are closed, so no new image copies start; finish the
	// running ones.
	if err := r.gen.WaitKept(ctx); err != nil {
		r.log.Warn("image copies were still being saved at exit", "err", err)
	}
}

// hosts are the addresses clients should use. With all interfaces, that is
// every LAN address and localhost; with -host or -local-only, only that one.
func (r *bridge) hosts() []string {
	switch h := r.base.host; {
	case h == "" || h == "0.0.0.0" || h == "::":
		return append(r.addrs(), "localhost")
	case h == "127.0.0.1" || h == "::1" || h == "localhost":
		return []string{"localhost"}
	default:
		return []string{h}
	}
}

// listenLabel shows a bound address the way people read it: "*:8081" for
// all interfaces.
func listenLabel(a net.Addr) string {
	tcp, ok := a.(*net.TCPAddr)
	if !ok {
		return a.String()
	}
	if tcp.IP == nil || tcp.IP.IsUnspecified() {
		return fmt.Sprintf("*:%d", tcp.Port)
	}
	return tcp.String()
}

func (r *bridge) addrs() []string {
	if r.base.localOnly || (r.base.host != "" && r.base.host != "0.0.0.0") {
		return nil
	}
	// Status asks for these four times a second, and twice each time.
	// Listing interfaces is slow on Windows (one system call per adapter,
	// many with VPN and virtual adapters), so the list is kept briefly; a
	// new Wi-Fi address shows within addrsTTL.
	r.addrsMu.Lock()
	defer r.addrsMu.Unlock()
	if r.addrsAt.IsZero() || time.Since(r.addrsAt) > addrsTTL {
		r.addrsList, r.addrsAt = r.lanAddrs(), time.Now()
	}
	return append([]string(nil), r.addrsList...)
}

// addrsTTL is how long the bridge keeps the LAN address list.
const addrsTTL = 5 * time.Second

// outputsDir is where test images are saved: an "outputs" folder next to
// the models folder (in a release package, next to dreambridge).
func outputsDir() string {
	return filepath.Join(filepath.Dir(downloadDir(modelDirs())), "outputs")
}

// freeSDURL returns sdURL when its port is free, or the same URL with a free
// port when another program listens there. busy tells which case it was.
func freeSDURL(sdURL string) (string, bool, error) {
	u, err := url.Parse(sdURL)
	if err != nil || u.Port() == "" {
		return "", false, fmt.Errorf("-sd-url must include a port to start sd-server, got %q", sdURL)
	}
	ln, err := net.Listen("tcp", u.Host)
	if err == nil {
		ln.Close()
		return sdURL, false, nil
	}
	ln, err = net.Listen("tcp", net.JoinHostPort(u.Hostname(), "0"))
	if err != nil {
		return "", true, fmt.Errorf("no free port for sd-server on %s: %w", u.Hostname(), err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	u.Host = net.JoinHostPort(u.Hostname(), strconv.Itoa(port))
	return u.String(), true, nil
}

func modeOr(m tui.GPUMode) tui.GPUMode {
	if m == "" {
		return tui.ModeNormal
	}
	return m
}

// gpuInUse says what runs the model, for the log check: "none" (no local
// model on sd-server), "default" (sd-server's default GPU, usually the
// dedicated one), "integrated", "cpu", or "custom" when the user's own
// sd-server arguments choose the backend.
func gpuInUse(c config) string {
	if c.engine != "sdserver" || c.model == "" {
		return "none"
	}
	if customBackend(c.sdArgs) {
		return "custom"
	}
	switch c.mode {
	case tui.ModeIGPU:
		return "integrated"
	case tui.ModeCPU:
		return "cpu"
	}
	return "default" // normal and safe mode
}

// customBackend reports whether the user's own sd-server arguments choose
// the backend, overriding the GPU mode.
func customBackend(sdArgs []string) bool {
	for _, a := range sdArgs {
		if a == "--backend" || strings.HasPrefix(a, "--backend=") {
			return true
		}
	}
	return false
}

// controlModel describes a model for the control port's catalog.
func controlModel(c config) server.Model {
	return server.Model{
		ID: c.modelID, Name: c.modelName, Description: "served by dreambridge (" + c.engine + ")",
		IsSDXL: c.isSDXL, GenerationSize: c.modelSize, Steps: c.steps, CFG: c.cfg, Scheduler: c.scheduler,
	}
}

// switchable lists the model files a control port client can switch to,
// by catalog id: the files in the models folders, like the installed models
// Local Dream lists. There are none without sd-server, with an sd-server
// started by someone else (-sd-url), or when -model-id names the model,
// since every file would get that id.
func (r *bridge) switchable() map[string]config {
	r.mu.Lock()
	base, choice := r.base, r.choice
	r.mu.Unlock()
	if base.set["model-id"] || (choice != nil && choice.External) || (base.sdServerBin == "" && findSDServer() == "") {
		return nil
	}
	out := map[string]config{}
	for _, f := range tui.FindModels(r.dirs()) {
		c := withModel(base, tui.Choice{ModelPath: f.Path})
		if c.modelID == server.UpscalerModelID {
			continue // /select takes this id as the upscaler, never the file
		}
		if _, dup := out[c.modelID]; !dup { // the first of equal names wins
			out[c.modelID] = c
		}
	}
	return out
}

// otherModels is the control port's list of models to switch to.
func (r *bridge) otherModels() []server.Model {
	files := r.switchable()
	out := make([]server.Model, 0, len(files))
	for _, c := range files {
		out = append(out, controlModel(c))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// switchTo starts the model a control port client selected: one from the
// models folders, or the model in use again (which may be elsewhere).
func (r *bridge) switchTo(id string) error {
	r.mu.Lock()
	cur, choice := r.cur, r.choice
	r.mu.Unlock()
	if choice != nil && id == cur.modelID {
		r.log.Info("a client switched back to the model in use", "model", cur.model)
		r.mu.Lock()
		r.clientSwitched = true
		r.mu.Unlock()
		return r.Use(*choice)
	}
	c, ok := r.switchable()[id]
	if !ok {
		err := fmt.Errorf("model %q is no longer in the models folder", id)
		// No sd-server output: it belongs to another model, and could
		// borrow a misleading hint such as running out of memory.
		r.recordWith(diag.KindStart, err, id, nil)
		return err
	}
	r.log.Info("a client switched models", "model", c.model)
	r.mu.Lock()
	r.clientSwitched = true
	r.mu.Unlock()
	return r.Use(tui.Choice{ModelPath: c.model})
}

// imagesDir is where copies of generated images go.
func (r *bridge) imagesDir() string { return filepath.Join(r.outputsDir, "images") }

// keepImage saves a copy of a generated image, as a backup: a client may
// lose the connection, or not show the result. The files go in one folder
// per day, named by time, request ID and seed, so a log line finds its
// image. Prompts are not saved, like they are not logged.
func (r *bridge) keepImage(id string, img image.Image, pngData []byte, seed uint32) {
	if pngData == nil {
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			r.saveFailed(id, err)
			return
		}
		pngData = buf.Bytes()
	}
	r.saveCopy(id, fmt.Sprintf("seed%d", seed), ".png", pngData)
}

// keepUpscale saves a copy of an upscaled image, the JPEG the client got,
// next to the generated images: a 4x PNG would be tens of MB.
func (r *bridge) keepUpscale(id string, jpg []byte) {
	r.saveCopy(id, "upscaled", ".jpg", jpg)
}

// saveCopy writes an image copy as images/<date>/<time>-<id>-<what><ext>.
func (r *bridge) saveCopy(id, what, ext string, data []byte) {
	now := time.Now()
	dir := filepath.Join(r.imagesDir(), now.Format("2006-01-02"))
	// Owner only: these are the clients' real images, saved without being
	// asked, so other users of the computer must not browse them.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		r.saveFailed(id, err)
		return
	}
	path, err := writeNew(filepath.Join(dir, fmt.Sprintf("%s-%s-%s", now.Format("150405"), id, what)), ext, data)
	if err != nil {
		r.saveFailed(id, err)
		return
	}
	r.log.Info("image saved", "id", id, "path", path)
}

// writeNew writes data to stem+ext, or stem-2+ext and so on when that file
// exists, and never replaces a file: two dreambridges can share a folder,
// and both count request IDs from r1.
func writeNew(stem, ext string, data []byte) (string, error) {
	for n := 1; n < 1000; n++ {
		path := stem + ext
		if n > 1 {
			path = fmt.Sprintf("%s-%d%s", stem, n, ext)
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(data)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(path)
			return "", err
		}
		return path, nil
	}
	return "", fmt.Errorf("no free file name for %s%s", stem, ext)
}

// saveFailed records an image copy that was not saved. The client got its
// result, so the generation itself still counts as done.
func (r *bridge) saveFailed(id string, err error) {
	// No sd-server output: it has no part in saving a file.
	f := r.failures.Add(diag.Failure{Kind: diag.KindSave, Error: fmt.Sprintf("image copy of %s not saved: %v", id, err)})
	r.log.Error("failure", "kind", f.Kind, "id", id, "err", err, "hint", f.Hint)
}

// upscalerBackend is the backend for the upscaler, following the GPU mode:
// a DGL job does not inherit sd-server's --backend, so CPU only mode would
// otherwise upscale on the GPU. The user's own --backend argument wins, as
// it does for sd-server, which takes the last one given (and only the
// "--backend value" form).
func upscalerBackend(c config) string {
	last, found := "", false
	for i, a := range c.sdArgs {
		if a == "--backend" && i+1 < len(c.sdArgs) {
			last, found = c.sdArgs[i+1], true
		}
	}
	if found {
		if strings.Contains(last, "=") {
			return "" // per component, like vae=cpu: not one backend
		}
		return last
	}
	switch c.mode {
	case tui.ModeCPU:
		return "cpu"
	case tui.ModeIGPU:
		return c.igpuBackend
	}
	return ""
}

// uniqueNames names files by their name without extension, adding -2, -3
// and so on to repeats: Local Dream keys its upscaler list by id, so equal
// ids, like 4x.pth and 4x.safetensors, would hide all but one.
func uniqueNames(files []string) []string {
	stems := make([]string, len(files))
	for i, f := range files {
		stems[i] = strings.TrimSuffix(filepath.Base(f), filepath.Ext(f))
	}
	return dedupeNames(stems)
}

// dedupeNames adds -2, -3 and so on to repeated names.
func dedupeNames(names []string) []string {
	used := map[string]bool{}
	out := make([]string, len(names))
	for i, base := range names {
		name := base
		for n := 2; used[name]; n++ {
			name = fmt.Sprintf("%s-%d", base, n)
		}
		used[name] = true
		out[i] = name
	}
	return out
}

// upscalerToken names an upscaler file in ASCII for the X-Upscaler-Path
// header: its name with other characters as '_', and a hash of its full
// path. The same file always gets the same token, so a client holding an
// older list cannot reach a different file that took over a name.
func upscalerToken(file string) string {
	stem := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	ascii := strings.Map(func(r rune) rune {
		if r < 128 && (r == '.' || r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return r
		}
		return '_'
	}, stem)
	sum := sha256.Sum256([]byte(file))
	return fmt.Sprintf("upscalers/%s-%x", ascii, sum[:4])
}

// LoRAs returns the LoRAs chosen in the terminal UI.
func (r *bridge) LoRAs() []tui.LoRA {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]tui.LoRA(nil), r.loras...)
}

// SetLoRAs replaces the chosen LoRAs; the next generation uses them.
func (r *bridge) SetLoRAs(loras []tui.LoRA) {
	r.mu.Lock()
	r.loras = append([]tui.LoRA(nil), loras...)
	r.mu.Unlock()
	r.log.Info("loras", "active", describeLoRAs(loras))
	r.saveSettings()
}

// activeLoRAs are the chosen LoRAs to send with a generation: those still
// in dir (sd-server fails the whole generation on a LoRA path it does not
// know), and not known to be for another family than the model's
// (sd-server would skip their weights and the image would look as if they
// were off). A LoRA is left out only on firm evidence for both families
// (header or catalog, never a name): a guess must not drop a LoRA that
// works. model is the model's family on that evidence.
func (r *bridge) activeLoRAs(dir string, model modelinfo.Family) []engine.LoRA {
	return r.toSend(r.LoRAs(), dir, model)
}

// toSend is activeLoRAs for a given snapshot of the chosen LoRAs.
func (r *bridge) toSend(chosen []tui.LoRA, dir string, model modelinfo.Family) []engine.LoRA {
	var out []engine.LoRA
	for _, l := range chosen {
		path := filepath.Join(dir, filepath.FromSlash(l.Rel))
		if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
			continue
		}
		lora := tui.LoRAFamilySure(path)
		if fits, known := modelinfo.Fits(lora, model); known && !fits {
			r.logSkippedLoRA(l.Rel, lora, model)
			continue
		}
		out = append(out, engine.LoRA{Path: l.Rel, Multiplier: l.Weight})
	}
	return out
}

// logSkippedLoRA logs, once per LoRA and model family, that a LoRA is left
// out of generations because it is for another family.
func (r *bridge) logSkippedLoRA(rel string, lora, model modelinfo.Family) {
	key := rel + "|" + string(model)
	r.mu.Lock()
	if r.skippedLoRAs == nil {
		r.skippedLoRAs = map[string]bool{}
	}
	seen := r.skippedLoRAs[key]
	r.skippedLoRAs[key] = true
	r.mu.Unlock()
	if !seen {
		r.log.Warn("lora not applied: it is for another model family", "lora", rel, "lora_family", string(lora), "model_family", string(model))
	}
}

// describeLoRAs lists LoRAs for the log and the report, like
// "pixel-art-xl.safetensors 0.8".
func describeLoRAs(loras []tui.LoRA) string {
	if len(loras) == 0 {
		return "none"
	}
	parts := make([]string, len(loras))
	for i, l := range loras {
		parts[i] = fmt.Sprintf("%s %g", l.Rel, l.Weight)
	}
	return strings.Join(parts, ", ")
}

// loraFolder is the LoRA folder sd-server gets: the first models folder's
// "loras" folder that exists, or else a new one in the download folder,
// where the picker saves LoRAs. Creating it up front means a LoRA
// downloaded while a model runs works without restarting sd-server.
func (r *bridge) loraFolder() string {
	// The user's own --lora-model-dir wins in sd-server (the last one),
	// so LoRAs are listed and checked there too.
	if dir := userLoRADir(r.base.sdArgs); dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			return abs
		}
		return dir
	}
	dirs := r.dirs()
	if dir, _ := tui.FindLoRAs(append(dirs, downloadDir(dirs))); dir != "" {
		return dir
	}
	dir, err := filepath.Abs(filepath.Join(downloadDir(dirs), tui.LoRAsDir))
	if err != nil {
		return ""
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		r.log.Warn("cannot create the LoRA folder", "dir", dir, "err", err)
		return ""
	}
	return dir
}

// userLoRADir is the last --lora-model-dir in the user's sd-server
// arguments, or "".
func userLoRADir(sdArgs []string) string {
	dir := ""
	for i, a := range sdArgs {
		if a == "--lora-model-dir" && i+1 < len(sdArgs) {
			dir = sdArgs[i+1]
		}
	}
	return dir
}

// reportLoRAs lists the active LoRAs for the diagnostics report, with the
// family each is for and whether it fits the model, since a mismatch
// fails generations or spoils them.
func reportLoRAs(loras []tui.LoRA, c config, results map[string]tui.LoRAResult) string {
	if len(loras) == 0 {
		return "none"
	}
	parts := make([]string, len(loras))
	for i, l := range loras {
		family := modelinfo.Unknown
		if c.loraDir != "" {
			family = tui.LoRAFamilyOf(filepath.Join(c.loraDir, filepath.FromSlash(l.Rel)))
		}
		note := "for unknown family"
		if family != modelinfo.Unknown {
			note = "for " + string(family)
			if fits, known := modelinfo.Fits(family, c.family); known && fits {
				note += ", fits the model"
			} else if known {
				note += ", does not fit the " + string(c.family) + " model"
			}
		}
		if res, ok := results[l.Rel]; ok && res.Total > 0 {
			note += fmt.Sprintf("; sd-server applied %d of %d parts, skipped %d", res.Applied, res.Total, res.Skipped)
		}
		parts[i] = fmt.Sprintf("%s %g (%s)", l.Rel, l.Weight, note)
	}
	return strings.Join(parts, ", ")
}

// LastModel is the model file started last, saved across runs, or "".
func (r *bridge) LastModel() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastModel
}

// ResetSettings puts the user's choices back to the defaults and saves
// them: normal GPU mode from the next start, no LoRAs, no last model.
func (r *bridge) ResetSettings() error {
	r.mu.Lock()
	r.mode, r.savedMode, r.loras, r.lastModel = tui.ModeNormal, "", nil, ""
	r.mu.Unlock()
	r.log.Info("settings reset to the defaults")
	return r.saveSettings()
}

// settingsSummary describes the saved settings for the diagnostics report.
func (r *bridge) settingsSummary() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.settingsFile == "" {
		return "not saved"
	}
	return describeSettings(r.settingsFile, r.savedMode, len(r.loras), r.lastModel)
}

// offlineSettingsSummary describes the settings file for -report, which
// runs without a bridge: a saved choice may be why dreambridge will not
// start, so the report must show it too.
func offlineSettingsSummary(path string) string {
	s, err := loadSettings(path)
	if err != nil {
		return path + " (" + err.Error() + ")"
	}
	return describeSettings(path, s.Mode, len(s.LoRAs), s.LastModel)
}

func describeSettings(path string, mode tui.GPUMode, loras int, last string) string {
	m := string(mode)
	if m == "" {
		m = "default"
	}
	if last == "" {
		last = "none"
	}
	return fmt.Sprintf("%s (gpu mode %s, %d LoRAs, last model %s)", path, m, loras, last)
}

// loraSender gives the engine the LoRAs for each generation, and logs
// which were sent with its request ID whenever some are chosen, so a LoRA
// that seems to do nothing can be checked: was it sent at all?
func (r *bridge) loraSender(dir string, family modelinfo.Family) func(id string) []engine.LoRA {
	return func(id string) []engine.LoRA {
		// One snapshot for what is sent and whether to log it: a change in
		// between must not send a LoRA without the line that says so.
		chosen := r.LoRAs()
		loras := r.toSend(chosen, dir, family)
		if len(chosen) > 0 {
			r.log.Info("loras sent", "id", id, "loras", describeSent(loras))
		}
		return loras
	}
}

// describeSent lists the LoRAs sent with a generation, like
// "pixel-art-xl.safetensors:0.8", or "none" when all were left out.
func describeSent(loras []engine.LoRA) string {
	if len(loras) == 0 {
		return "none"
	}
	parts := make([]string, len(loras))
	for i, l := range loras {
		parts[i] = fmt.Sprintf("%s:%g", l.Path, l.Multiplier)
	}
	return strings.Join(parts, ",")
}

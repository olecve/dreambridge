// Command ld-adapter serves the Local Dream HTTP API on a desktop machine and
// forwards the work to an image generation engine.
//
// Engines:
//
//	fake      no model needed; draws test patterns (for client testing)
//	sdserver  stable-diffusion.cpp's sd-server (Metal on macOS, Vulkan on Windows)
//
// Examples:
//
//	ld-adapter -engine fake
//	ld-adapter -engine sdserver -sd-url http://127.0.0.1:1234
//	ld-adapter -engine sdserver -sd-server-bin ./sd-server -- -m model.gguf --steps 20
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/olecve/local-dream-adapter/internal/engine"
	"github.com/olecve/local-dream-adapter/internal/server"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

type config struct {
	engine      string
	listenAll   bool
	host        string
	port        int
	controlPort int

	fakeStepDelay time.Duration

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
}

func main() {
	cfg := parseFlags()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(cfg, log); err != nil {
		log.Error("exiting", "err", err)
		os.Exit(1)
	}
}

func parseFlags() config {
	var c config
	flag.StringVar(&c.engine, "engine", "fake", "engine: fake or sdserver")
	flag.BoolVar(&c.listenAll, "listen-all", false, "listen on all interfaces (LAN access), like Local Dream's --listen_all")
	flag.StringVar(&c.host, "host", "127.0.0.1", "address to listen on (ignored with -listen-all)")
	flag.IntVar(&c.port, "port", 8081, "generation port (/generate, /health, /tokenize, /upscale)")
	flag.IntVar(&c.controlPort, "control-port", 8808, "host-mode control port (/info, /models, /select, /status, /stop); 0 disables it")
	flag.DurationVar(&c.fakeStepDelay, "fake-step-delay", 100*time.Millisecond, "fake engine: time per step")
	flag.StringVar(&c.sdURL, "sd-url", "http://127.0.0.1:1234", "sdserver engine: sd-server address")
	flag.StringVar(&c.sdServerBin, "sd-server-bin", "", "sdserver engine: start this sd-server binary; arguments after -- are passed to it")
	flag.StringVar(&c.modelID, "model-id", "", "model id in the /models catalog (default: engine name)")
	flag.StringVar(&c.modelName, "model-name", "", "model name in the /models catalog (default: model id)")
	flag.IntVar(&c.modelSize, "model-size", 512, "model's native generation size in the catalog")
	flag.BoolVar(&c.isSDXL, "sdxl", false, "mark the model as SDXL in the catalog")
	flag.IntVar(&c.steps, "default-steps", 20, "default steps in the catalog")
	flag.Float64Var(&c.cfg, "default-cfg", 7, "default CFG in the catalog")
	flag.StringVar(&c.scheduler, "default-scheduler", "dpm", "default scheduler in the catalog (Local Dream name)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: %s [flags] [-- sd-server args]\n\n", filepath.Base(os.Args[0]))
		flag.PrintDefaults()
	}
	flag.Parse()
	if *showVersion {
		fmt.Println("ld-adapter", version)
		os.Exit(0)
	}
	c.sdArgs = flag.Args()
	if c.modelID == "" {
		c.modelID = c.engine
	}
	if c.modelName == "" {
		c.modelName = c.modelID
	}
	if c.listenAll {
		c.host = "0.0.0.0"
	}
	return c
}

func run(cfg config, log *slog.Logger) error {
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
			if proc, err = startSDServer(cfg, log); err != nil {
				return err
			}
			defer proc.stop(log)
			// Serve right away; /health answers 503 until a model is loaded.
			go waitHealthy(ctx, sd, proc, log)
		} else if err := sd.Health(ctx); err != nil {
			// Not fatal: sd-server may be started later. /health reports it.
			log.Warn("sd-server is not ready yet", "err", err)
		}
	default:
		return fmt.Errorf("unknown engine %q (want fake or sdserver)", cfg.engine)
	}

	gen := &server.Generation{Engine: eng, Log: log}
	servers := []*http.Server{{Addr: net.JoinHostPort(cfg.host, fmt.Sprint(cfg.port)), Handler: gen.Handler()}}
	if cfg.controlPort != 0 {
		device, _ := os.Hostname()
		ctl := &server.Control{
			Engine: eng,
			Model: server.Model{
				ID: cfg.modelID, Name: cfg.modelName, Description: "served by ld-adapter (" + eng.Name() + ")",
				IsSDXL: cfg.isSDXL, GenerationSize: cfg.modelSize,
				Steps: cfg.steps, CFG: cfg.cfg, Scheduler: cfg.scheduler,
			},
			Upscalers: upscalers,
			Device:    device,
			Version:   "ld-adapter " + version,
			Log:       log,
		}
		servers = append(servers, &http.Server{Addr: net.JoinHostPort(cfg.host, fmt.Sprint(cfg.controlPort)), Handler: ctl.Handler()})
	}

	errc := make(chan error, len(servers))
	for _, s := range servers {
		ln, err := net.Listen("tcp", s.Addr)
		if err != nil {
			return err
		}
		log.Info("listening", "addr", s.Addr, "engine", eng.Name())
		go func() { errc <- s.Serve(ln) }()
	}

	var procExited <-chan struct{} // nil, so never ready, without a child
	if proc != nil {
		procExited = proc.exited
	}
	select {
	case <-ctx.Done():
		log.Info("shutting down")
	case <-procExited:
		return fmt.Errorf("sd-server exited: %v", proc.err)
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(shutdownCtx)
	}
	return nil
}

// child is a started sd-server process. exited is closed once it has exited.
type child struct {
	cmd    *exec.Cmd
	exited chan struct{}
	err    error
}

// startSDServer launches sd-server, listening on the host and port of -sd-url.
func startSDServer(cfg config, log *slog.Logger) (*child, error) {
	u, err := url.Parse(cfg.sdURL)
	if err != nil || u.Port() == "" {
		return nil, fmt.Errorf("-sd-url must include a port to start sd-server, got %q", cfg.sdURL)
	}
	args := append([]string{"--listen-ip", u.Hostname(), "--listen-port", u.Port()}, cfg.sdArgs...)
	cmd := exec.Command(cfg.sdServerBin, args...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	log.Info("starting sd-server", "bin", cfg.sdServerBin, "args", strings.Join(args, " "))
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start sd-server: %w", err)
	}
	c := &child{cmd: cmd, exited: make(chan struct{})}
	go func() {
		c.err = cmd.Wait()
		close(c.exited)
	}()
	return c, nil
}

// waitHealthy logs once sd-server answers with a model, and reminds every
// minute while it does not. Loading a large model and compiling GPU shaders
// can take a few minutes; with no model at all it never becomes ready.
func waitHealthy(ctx context.Context, sd *engine.SDServer, c *child, log *slog.Logger) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	start := time.Now()
	lastWarn := start
	for {
		select {
		case <-c.exited:
			return
		case <-ctx.Done():
			return
		case <-tick.C:
			err := sd.Health(ctx)
			if err == nil {
				log.Info("sd-server is ready", "after", time.Since(start).Round(time.Second))
				return
			}
			if time.Since(lastWarn) >= time.Minute {
				log.Warn("sd-server still not ready", "err", err)
				lastWarn = time.Now()
			}
		}
	}
}

// stop asks sd-server to exit and kills it if it has not exited in time.
func (c *child) stop(log *slog.Logger) {
	select {
	case <-c.exited:
		return
	default:
	}
	log.Info("stopping sd-server")
	_ = interruptProcess(c.cmd.Process)
	select {
	case <-c.exited:
	case <-time.After(10 * time.Second):
		_ = c.cmd.Process.Kill()
		<-c.exited
	}
}

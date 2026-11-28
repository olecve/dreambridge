package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/olecve/dreambridge/internal/download"
	"github.com/olecve/dreambridge/internal/engine"
	"github.com/olecve/dreambridge/internal/tui"
)

// safeModeArgs make sd-server gentler on the GPU: the final image decoding
// (the VAE), the biggest single burst of GPU work, runs on the CPU and in
// tiles. Some laptops crash or reset the graphics driver under that burst.
var safeModeArgs = []string{"--vae-tiling", "--backend", "vae=cpu"}

// cpuOnlyArgs keep sd-server off the GPU entirely. Tiling keeps the memory
// for the final decoding small.
var cpuOnlyArgs = []string{"--backend", "cpu", "--vae-tiling"}

// child is a started sd-server process. exited is closed once it has exited.
type child struct {
	cmd    *exec.Cmd
	exited chan struct{}
	err    error
}

// startSDServer launches sd-server, listening on the host and port of
// -sd-url. Its output goes to out.
func startSDServer(cfg config, out io.Writer, log *slog.Logger) (*child, error) {
	u, err := url.Parse(cfg.sdURL)
	if err != nil || u.Port() == "" {
		return nil, fmt.Errorf("-sd-url must include a port to start sd-server, got %q", cfg.sdURL)
	}
	args := []string{"--listen-ip", u.Hostname(), "--listen-port", u.Port()}
	if cfg.model != "" {
		args = append(args, "-m", cfg.model)
	}
	for _, dir := range upscalerRoots(cfg.upscalers) {
		args = append(args, "--model-dir", dir)
	}
	if cfg.loraDir != "" && userLoRADir(cfg.sdArgs) == "" {
		args = append(args, "--lora-model-dir", cfg.loraDir)
	}
	if len(cfg.upscalers) > 0 {
		// A finished upscale job keeps its whole image, base64, until it
		// expires (600 s by default); dreambridge reads it at once.
		args = append(args, "--completed-ttl-seconds", "60")
	}
	switch cfg.mode {
	case tui.ModeSafe:
		args = append(args, safeModeArgs...)
	case tui.ModeCPU:
		args = append(args, cpuOnlyArgs...)
	case tui.ModeIGPU:
		args = append(args, "--backend", cfg.igpuBackend)
	}
	// The user's own arguments come last, so they can override the mode.
	args = append(args, cfg.sdArgs...)
	cmd := exec.Command(cfg.sdServerBin, args...)
	cmd.Stdout, cmd.Stderr = out, out
	prepareChild(cmd)
	log.Info("starting sd-server", "bin", cfg.sdServerBin, "args", strings.Join(args, " "))
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start sd-server: %w", err)
	}
	release, err := ownChild(cmd)
	if err != nil {
		log.Warn("sd-server may keep running if dreambridge is killed", "err", err)
	}
	c := &child{cmd: cmd, exited: make(chan struct{})}
	go func() {
		c.err = cmd.Wait()
		release()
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

// stopGrace is how long sd-server gets to exit before it is killed.
var stopGrace = 10 * time.Second

// stop asks sd-server to exit, kills it if it has not exited in time, and
// gives up waiting after that, so a stuck process cannot hang dreambridge.
func (c *child) stop(log *slog.Logger) {
	select {
	case <-c.exited:
		return
	default:
	}
	log.Info("stopping sd-server")
	if err := interruptProcess(c.cmd.Process); err != nil {
		log.Warn("cannot ask sd-server to stop", "err", err)
	}
	select {
	case <-c.exited:
		return
	case <-time.After(stopGrace):
	}
	log.Warn("sd-server did not stop in time, killing it", "grace", stopGrace)
	if err := c.cmd.Process.Kill(); err != nil {
		log.Warn("cannot kill sd-server", "err", err)
	}
	select {
	case <-c.exited:
	case <-time.After(5 * time.Second):
		log.Error("sd-server did not exit after being killed", "pid", c.cmd.Process.Pid)
	}
}

// baseDirs are where dreambridge looks for sd-server and models: next to the
// executable, its parent (for dist/dreambridge in a source checkout), and the
// working directory.
func baseDirs() []string {
	var dirs []string
	if exe, err := os.Executable(); err == nil {
		if exe, err = filepath.EvalSymlinks(exe); err == nil {
			dir := filepath.Dir(exe)
			dirs = append(dirs, dir, filepath.Dir(dir))
		}
	}
	if wd, err := os.Getwd(); err == nil {
		dirs = append(dirs, wd)
	}
	return dedupe(dirs)
}

// findSDServer looks for an sd-server binary in the usual places: the
// "sdcpp" folder of a release package, or a source build in third_party.
func findSDServer() string {
	name := "sd-server"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	var candidates []string
	for _, d := range baseDirs() {
		candidates = append(candidates,
			filepath.Join(d, "sdcpp", name),
			filepath.Join(d, name),
			filepath.Join(d, "third_party", "stable-diffusion.cpp", "build", "bin", name),
			filepath.Join(d, "third_party", "sdcpp", name),
		)
	}
	return tui.FindFile(candidates)
}

// modelDirs are the existing folders where the setup menu looks for models.
func modelDirs() []string {
	var dirs []string
	for _, d := range baseDirs() {
		dirs = append(dirs, filepath.Join(d, "models"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, "models"))
	}
	var existing []string
	for _, d := range dedupe(dirs) {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			existing = append(existing, d)
		}
	}
	return existing
}

// downloadDir is where the setup menu saves downloads: the first existing
// models folder, or a new "models" folder next to dreambridge.
func downloadDir(existing []string) string {
	if len(existing) > 0 {
		return existing[0]
	}
	if exe, err := os.Executable(); err == nil {
		if exe, err = filepath.EvalSymlinks(exe); err == nil {
			return filepath.Join(filepath.Dir(exe), "models")
		}
	}
	return "models"
}

// downloadInto returns the setup menu's download function, saving into dir.
func downloadInto(dir string) tui.DownloadFunc { return fetchInto(dir, download.KindModel) }

// downloadUpscalersInto downloads upscaler files (.pth and the like) into
// dir, the models folder's "upscalers" folder.
func downloadUpscalersInto(dir string) tui.DownloadFunc { return fetchInto(dir, download.KindUpscaler) }

// downloadLoRAsInto downloads LoRA files into dir, the models folder's
// "loras" folder.
func downloadLoRAsInto(dir string) tui.DownloadFunc { return fetchInto(dir, download.KindLoRA) }

func fetchInto(dir string, kind download.Kind) tui.DownloadFunc {
	d := &download.Downloader{Tokens: download.TokensFromEnv()}
	return func(ctx context.Context, rawURL, fileName string, progress func(done, total int64)) (string, error) {
		link, err := download.Normalize(rawURL)
		if err != nil {
			return "", err
		}
		return d.Fetch(ctx, download.Request{URL: link, Dir: dir, FileName: fileName, Kind: kind}, progress)
	}
}

func dedupe(list []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range list {
		if abs, err := filepath.Abs(s); err == nil {
			s = abs
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// upscalerRoots are the models folders that hold the upscaler files: the
// parents of their "upscalers" folders, once each.
func upscalerRoots(files []string) []string {
	var roots []string
	seen := map[string]bool{}
	for _, f := range files {
		root := filepath.Dir(filepath.Dir(f))
		if !seen[root] {
			seen[root] = true
			roots = append(roots, root)
		}
	}
	return roots
}

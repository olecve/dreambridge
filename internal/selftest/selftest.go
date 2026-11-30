// Package selftest generates one test image through dreambridge's own
// /generate endpoint, the same way a client does, and saves it as a PNG.
// It proves the whole path works: HTTP protocol, engine and model.
package selftest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Default test prompt. A fixed prompt and seed make results comparable
// between runs and machines.
const (
	DefaultPrompt   = "a photo of a red fox sitting in fresh snow, detailed fur, soft morning light"
	DefaultNegative = "blurry, low quality, deformed"
	DefaultSeed     = 42
)

// Options describes the test generation.
type Options struct {
	BaseURL   string // generation port, for example http://127.0.0.1:8081
	OutDir    string // where the PNG is saved
	Prompt    string
	Negative  string
	Steps     int
	CFG       float64
	Width     int
	Height    int
	Seed      uint32
	Scheduler string // API scheduler name, "" for the server's default
	Client    *http.Client
	// Progress, if set, is called for each progress event.
	Progress func(step, total int)
}

// Result describes a finished test.
type Result struct {
	Path        string
	Took        time.Duration // wall time, including HTTP and image transfer
	GenMs       int64         // generation_time_ms reported by the server
	FirstStepMs int64
	Width       int
	Height      int
	// Warning is set when the image looks wrong, for example a single color.
	Warning string
}

// Run sends one /generate request and saves the result.
func Run(ctx context.Context, opt Options) (Result, error) {
	if opt.Prompt == "" {
		opt.Prompt, opt.Negative = DefaultPrompt, DefaultNegative
	}
	if opt.Seed == 0 {
		opt.Seed = DefaultSeed
	}
	client := opt.Client
	if client == nil {
		client = http.DefaultClient
	}
	body, _ := json.Marshal(map[string]any{
		"prompt":          opt.Prompt,
		"negative_prompt": opt.Negative,
		"steps":           opt.Steps,
		"cfg":             opt.CFG,
		"width":           opt.Width,
		"height":          opt.Height,
		"seed":            opt.Seed,
		"scheduler":       opt.Scheduler,
		"output_format":   "png",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(opt.BaseURL, "/")+"/generate", bytes.NewReader(body))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Content-Type", "application/json")

	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return Result{}, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error struct{ Message string } `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&e)
		return Result{}, fmt.Errorf("HTTP %d: %s", resp.StatusCode, e.Error.Message)
	}

	var complete struct {
		Image            string `json:"image"`
		Width            int    `json:"width"`
		Height           int    `json:"height"`
		GenerationTimeMs int64  `json:"generation_time_ms"`
		FirstStepTimeMs  int64  `json:"first_step_time_ms"`
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 256<<20)
	event := ""
	got := false
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data := []byte(strings.TrimPrefix(line, "data: "))
			switch event {
			case "progress":
				var p struct{ Step, TotalSteps int }
				var raw struct {
					Step       int `json:"step"`
					TotalSteps int `json:"total_steps"`
				}
				if json.Unmarshal(data, &raw) == nil && opt.Progress != nil {
					p.Step, p.TotalSteps = raw.Step, raw.TotalSteps
					opt.Progress(p.Step, p.TotalSteps)
				}
			case "error":
				var e struct{ Message string }
				_ = json.Unmarshal(data, &e)
				return Result{}, errors.New(e.Message)
			case "complete":
				if err := json.Unmarshal(data, &complete); err != nil {
					return Result{}, fmt.Errorf("bad complete event: %w", err)
				}
				got = true
			}
		}
	}
	if err := sc.Err(); err != nil {
		return Result{}, fmt.Errorf("reading the event stream: %w", err)
	}
	if !got {
		return Result{}, errors.New("the stream ended without a complete event")
	}
	took := time.Since(start)

	pngData, err := base64.StdEncoding.DecodeString(complete.Image)
	if err != nil {
		return Result{}, fmt.Errorf("bad image data: %w", err)
	}
	img, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		return Result{}, fmt.Errorf("the result is not a PNG: %w", err)
	}

	if err := os.MkdirAll(opt.OutDir, 0o755); err != nil {
		return Result{}, err
	}
	name := fmt.Sprintf("test-%s-seed%d.png", time.Now().Format("20060102-150405"), opt.Seed)
	path := filepath.Join(opt.OutDir, name)
	if err := os.WriteFile(path, pngData, 0o644); err != nil {
		return Result{}, err
	}
	abs, _ := filepath.Abs(path)
	return Result{
		Path: abs, Took: took, GenMs: complete.GenerationTimeMs, FirstStepMs: complete.FirstStepTimeMs,
		Width: complete.Width, Height: complete.Height, Warning: check(img),
	}, nil
}

// check looks for results that usually mean a broken setup: one solid
// color (often black from a failed VAE or a safety filter).
func check(img image.Image) string {
	b := img.Bounds()
	if b.Empty() {
		return "the image is empty"
	}
	first := img.At(b.Min.X, b.Min.Y)
	r0, g0, b0, _ := first.RGBA()
	step := max(1, min(b.Dx(), b.Dy())/32)
	for y := b.Min.Y; y < b.Max.Y; y += step {
		for x := b.Min.X; x < b.Max.X; x += step {
			r, g, bb, _ := img.At(x, y).RGBA()
			if r != r0 || g != g0 || bb != b0 {
				return ""
			}
		}
	}
	return "the image is a single color; the model, its settings (steps, CFG, size) or the VAE may be wrong"
}

// Package server implements dreambridge's HTTP API, for now compatible with
// the Local Dream app's, on top of an engine: the generation port (/generate, /health, /tokenize, /upscale) and
// the host-mode control port (/info, /models, /select, /status, /stop).
package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/olecve/dreambridge/internal/engine"
	"github.com/olecve/dreambridge/internal/imageutil"
)

// maxBodyBytes bounds request bodies. img2img sends base64 images, and
// /upscale sends raw RGB, so this is far larger than the control port's.
const maxBodyBytes = 64 << 20

// Generation serves the generation port.
type Generation struct {
	Engine engine.Engine
	Log    *slog.Logger
	// Events, if set, receives requests and generation progress.
	Events Events
	// FixedCanvas, if set, reports whether the current model renders on a
	// fixed 1024×1024 canvas (SDXL), where aspect_ratio picks the shape.
	FixedCanvas func() bool
	// Profile, if set, describes the current model, to warn about settings
	// that do not suit it.
	Profile func() ModelProfile
	// Keep, if set, gets every finished image before it is sent, for
	// example to save a copy; a client that never shows the result does not
	// lose it. pngData is the encoded result when the client asked for PNG,
	// else nil. Keep runs in its own goroutine.
	Keep func(id string, img image.Image, pngData []byte, seed uint32)
	// KeepUpscale, if set, gets every upscaled image as the JPEG sent to
	// the client, for a copy like Keep's. It shares Keep's limit on saves
	// waiting at once, and WaitKept waits for it too.
	KeepUpscale func(id string, jpeg []byte)

	// keepSlots limits the Keep calls that run at once. Each holds an image,
	// so saves that fall behind (a slow or stalled disk) must not pile up.
	keepSlots chan struct{}
	keeping   sync.WaitGroup // running Keep calls, for WaitKept

	// slot serializes engine work, like g_generation_mutex in Local Dream.
	// It is a one-slot semaphore, so waiting for it can be cancelled.
	slot     chan struct{}
	slotOnce sync.Once

	// queuedHook, if set, is called when a request starts waiting for the
	// engine. Tests use it to know a request is really queued.
	queuedHook func()

	// The running generation's cancel function, and whether Pause stopped it.
	curMu     sync.Mutex
	cancelCur context.CancelFunc
	paused    bool
}

// errModelChanged ends requests that were queued or running when the model
// was switched.
var errModelChanged = errors.New("the model was changed while this request waited or ran; send it again")

// Pause stops the running generation and blocks new ones until the returned
// function is called. Model switching uses it, so no request runs on the old
// model while it is replaced, and none leaks onto the new one.
func (g *Generation) Pause() (resume func()) {
	g.curMu.Lock()
	g.paused = true
	if g.cancelCur != nil {
		g.cancelCur()
	}
	g.curMu.Unlock()
	_ = g.acquire(context.Background())
	return func() {
		g.curMu.Lock()
		g.paused = false
		g.curMu.Unlock()
		g.release()
	}
}

// acquire waits for the engine, or returns ctx's error when the client gives
// up first, so an abandoned request leaves the queue at once.
func (g *Generation) acquire(ctx context.Context) error {
	g.slotOnce.Do(g.initSlots)
	select {
	case g.slot <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	// When the slot frees up as the client hangs up, select picks either
	// case; never start work for a request that is already gone.
	if err := ctx.Err(); err != nil {
		g.release()
		return err
	}
	return nil
}

func (g *Generation) release() { <-g.slot }

// Limits that keep one client or one stuck engine from blocking the rest.
const (
	// writeTimeout bounds each write to a client's event stream.
	writeTimeout = 30 * time.Second
	// generateTimeout bounds one generation, including the engine's work.
	generateTimeout = 60 * time.Minute
)

// Handler returns the routes with Local Dream's CORS headers.
func (g *Generation) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", g.health)
	mux.HandleFunc("POST /generate", g.generate)
	mux.HandleFunc("POST /tokenize", g.tokenize)
	mux.HandleFunc("POST /upscale", g.upscale)
	return withRequestEvents("generation", eventsOrNoop(g.Events), withCORS(mux))
}

func (g *Generation) health(w http.ResponseWriter, r *http.Request) {
	if err := g.Engine.Health(r.Context()); err != nil {
		// Clients poll /health often while a model loads; keep it out of the
		// normal log.
		g.Log.Debug("health check failed", "err", err)
		writeError(w, http.StatusServiceUnavailable, "server_error", err.Error())
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (g *Generation) generate(w http.ResponseWriter, r *http.Request) {
	// Note the model before parsing: parsing depends on it (SDXL sizes) and
	// can take a while (image decoding), so a switch during it must be seen.
	rev := engine.RevisionOf(g.Engine)
	fixed := g.FixedCanvas != nil && g.FixedCanvas()
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "request_error", "Read body: "+err.Error())
		return
	}
	id := requestID(r)
	req, err := parseGenerate(data, parseOptions{FixedCanvas: fixed})
	if err != nil {
		var je errJSON
		msg := "Invalid Arg: " + err.Error()
		if errors.As(err, &je) {
			msg = "Invalid JSON: " + err.Error()
		}
		g.Log.Warn("generate rejected", "id", id, "reason", msg)
		writeError(w, http.StatusBadRequest, "request_error", msg)
		return
	}
	if g.Profile != nil {
		for _, w := range settingsWarnings(g.Profile(), req.Request) {
			g.Log.Warn("settings do not suit the model", "id", id, "warning", w)
			eventsOrNoop(g.Events).SettingsWarning(w)
		}
	}
	// Prompts and images stay out of the log; settings are enough to debug.
	g.Log.Info("generate",
		"id", id, "steps", req.Steps, "cfg", req.CFG, "seed", req.Seed,
		"size", fmt.Sprintf("%dx%d", req.Width, req.Height), "scheduler", req.Scheduler,
		"img2img", req.InitImage != nil, "mask", req.Mask != nil)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	sse := &sseWriter{w: w, rc: http.NewResponseController(w)}

	queued := time.Now()
	if g.queuedHook != nil {
		g.queuedHook()
	}
	if err := g.acquire(r.Context()); err != nil {
		return // the client hung up while waiting
	}
	defer g.release()
	timing := Timing{Queue: time.Since(queued)}
	ctx, cancel := context.WithTimeout(r.Context(), generateTimeout)
	defer cancel()
	g.curMu.Lock()
	paused := g.paused
	if !paused {
		g.cancelCur = cancel
	}
	g.curMu.Unlock()
	// Reject requests that got the lock while a switch is pending, or after
	// one: they were sent for the old model.
	if paused || engine.RevisionOf(g.Engine) != rev {
		g.Log.Warn("generate rejected", "id", id, "reason", errModelChanged)
		setOutcome(w, "failed: model changed")
		_ = sse.send("error", map[string]any{"type": "error", "message": errModelChanged.Error()})
		return
	}
	defer func() {
		g.curMu.Lock()
		g.cancelCur = nil
		g.curMu.Unlock()
	}()

	// Logged after the queue: the log check follows a request from here.
	g.Log.Info("generation started", "id", id, "queue_ms", timing.Queue.Milliseconds())
	ev := eventsOrNoop(g.Events)
	ev.GenerateStart(req.Prompt, req.Width, req.Height, req.Steps)
	start := time.Now()
	var progressTime time.Duration // delivering progress, not the engine's work
	lastQuarter := 0
	req.Request.ID = id
	res, err := g.Engine.Generate(ctx, req.Request, func(step, total int, preview image.Image) (err error) {
		began := time.Now()
		defer func() { progressTime += time.Since(began) }()
		// Milestones in the log show how far a generation got if the whole
		// computer crashes during it.
		if total > 0 {
			if q := step * 4 / total; q > lastQuarter && q < 4 {
				lastQuarter = q
				g.Log.Info("generation progress", "id", id, "step", step, "total", total)
			}
		}
		ev.GenerateProgress(step, total)
		ev := map[string]any{"type": "progress", "step": step, "total_steps": total}
		if preview != nil {
			b64, err := imageutil.EncodeBase64(preview, req.PreviewFormat)
			if err == nil {
				ev["image"] = b64
				ev["format"] = req.PreviewFormat
			}
		}
		// A failed write means the client hung up. Returning the error
		// stops the engine instead of finishing an image nobody receives.
		if err := sse.send("progress", ev); err != nil {
			return fmt.Errorf("client disconnected, generation aborted: %w", err)
		}
		return nil
	})
	if err != nil {
		g.curMu.Lock()
		if g.paused && r.Context().Err() == nil {
			err = errModelChanged
		}
		g.curMu.Unlock()
		timing.Engine, timing.Progress = time.Since(start)-progressTime, progressTime
		ev.GenerateDone(timing, err)
		g.Log.Warn("generation failed", "id", id, "err", err, "queue_ms", timing.Queue.Milliseconds(), "engine_ms", timing.Engine.Milliseconds())
		setOutcome(w, "failed: "+err.Error())
		_ = sse.send("error", map[string]any{"type": "error", "message": err.Error()})
		return
	}
	timing.Engine, timing.Progress, timing.FirstStepMs = time.Since(start)-progressTime, progressTime, res.FirstStepMs

	b := res.Image.Bounds()
	encStart := time.Now()
	encoded, err := imageutil.Encode(res.Image, req.OutputFormat)
	enc := base64.StdEncoding.EncodeToString(encoded)
	timing.Encode = time.Since(encStart)
	if err != nil {
		err = fmt.Errorf("encode result: %w", err)
		ev.GenerateDone(timing, err)
		g.Log.Warn("generation failed", "id", id, "err", err)
		setOutcome(w, "failed: "+err.Error())
		_ = sse.send("error", map[string]any{"type": "error", "message": err.Error()})
		return
	}
	if g.Keep != nil {
		var pngData []byte
		if req.OutputFormat == imageutil.FormatPNG {
			pngData = encoded
		}
		g.keep(id, res.Image, pngData, res.Seed)
	}
	g.Log.Info("sending result", "id", id, "engine_ms", timing.Engine.Milliseconds())
	sendStart := time.Now()
	sendErr := sse.send("complete", map[string]any{
		"type":               "complete",
		"image":              enc,
		"format":             req.OutputFormat,
		"seed":               res.Seed,
		"width":              b.Dx(),
		"height":             b.Dy(),
		"channels":           3,
		"generation_time_ms": timing.Engine.Milliseconds(),
		"first_step_time_ms": res.FirstStepMs,
	})
	timing.Send = time.Since(sendStart)
	if sendErr != nil {
		sendErr = fmt.Errorf("client disconnected before the result was sent: %w", sendErr)
		setOutcome(w, "failed: "+sendErr.Error())
	}
	ev.GenerateDone(timing, sendErr)
	if sendErr != nil {
		// The image is done but did not arrive: a failure, as the dashboard
		// counts it.
		g.Log.Warn("generation failed", "id", id, "err", sendErr, "engine_ms", timing.Engine.Milliseconds())
		return
	}
	g.Log.Info("generation done", "id", id, "total_ms", timing.Total().Milliseconds(),
		"queue_ms", timing.Queue.Milliseconds(), "engine_ms", timing.Engine.Milliseconds(), "progress_ms", timing.Progress.Milliseconds(),
		"first_step_ms", res.FirstStepMs, "encode_ms", timing.Encode.Milliseconds(), "send_ms", timing.Send.Milliseconds())
}

// tokenRe approximates CLIP's tokenizer: words, single digits and single
// punctuation marks each count as one token. Real BPE splits rare words into
// several tokens, so this undercounts somewhat; it is good enough for a
// prompt length indicator.
var tokenRe = regexp.MustCompile(`[\p{L}]+|\p{N}|[^\s\p{L}\p{N}]`)

func (g *Generation) tokenize(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Prompt string `json:"prompt"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "tokenize_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"count": len(tokenRe.FindAllStringIndex(body.Prompt, -1)) + 2, // + BOS and EOS
		// 0 means "no fixed limit", what Local Dream reports for its
		// chunking MNN and DiT models.
		"max_length":      0,
		"overflow_offset": -1,
	})
}

func (g *Generation) upscale(w http.ResponseWriter, r *http.Request) {
	rev := engine.RevisionOf(g.Engine)
	width, errW := strconv.Atoi(r.Header.Get("X-Image-Width"))
	height, errH := strconv.Atoi(r.Header.Get("X-Image-Height"))
	switch {
	case r.Header.Get("X-Image-Width") == "":
		writeError(w, http.StatusBadRequest, "request_error", "Invalid Arg: Missing 'X-Image-Width' header")
		return
	case r.Header.Get("X-Image-Height") == "":
		writeError(w, http.StatusBadRequest, "request_error", "Invalid Arg: Missing 'X-Image-Height' header")
		return
	case r.Header.Get("X-Upscaler-Path") == "":
		writeError(w, http.StatusBadRequest, "request_error", "Invalid Arg: Missing 'X-Upscaler-Path' header")
		return
	case errW != nil || errH != nil || width <= 0 || height <= 0 || width > maxSide || height > maxSide:
		writeError(w, http.StatusBadRequest, "request_error", "Invalid Arg: bad image size headers")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "request_error", "Read body: "+err.Error())
		return
	}
	img, err := imageutil.FromRGB(data, width, height)
	if err != nil {
		writeError(w, http.StatusBadRequest, "request_error", "Invalid Arg: "+err.Error())
		return
	}

	if err := g.acquire(r.Context()); err != nil {
		return // the client hung up while waiting
	}
	// Like a generation: a time limit, and a model switch stops it, so a
	// stalled upscale cannot hold the engine.
	ctx, cancel := context.WithTimeout(r.Context(), upscaleTimeout)
	defer cancel()
	g.curMu.Lock()
	paused := g.paused
	if !paused {
		g.cancelCur = cancel
	}
	g.curMu.Unlock()
	if paused || engine.RevisionOf(g.Engine) != rev {
		g.release()
		g.Log.Warn("upscale rejected", "id", requestID(r), "reason", errModelChanged)
		writeError(w, http.StatusConflict, "request_error", errModelChanged.Error())
		return
	}
	start := time.Now()
	out, err := g.Engine.Upscale(ctx, img, r.Header.Get("X-Upscaler-Path"))
	duration := time.Since(start)
	g.curMu.Lock()
	g.cancelCur = nil
	g.curMu.Unlock()
	if err != nil && !errors.Is(err, engine.ErrNotSupported) {
		// Before releasing the engine: a model switch could otherwise
		// replace the model and its output before the failure is recorded.
		g.Log.Warn("upscale failed", "id", requestID(r), "err", err, "ms", duration.Milliseconds())
		if f, ok := g.Events.(UpscaleFailures); ok && !errors.Is(err, context.Canceled) {
			f.UpscaleFailed(requestID(r), err)
		}
	}
	g.release()
	if errors.Is(err, engine.ErrNotSupported) {
		writeError(w, http.StatusNotImplemented, "server_error", "Server Err: upscale "+err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "server_error", "Server Err: "+err.Error())
		return
	}

	jpg, err := imageutil.Encode(out, imageutil.FormatJPEG)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "server_error", "Server Err: "+err.Error())
		return
	}
	if g.KeepUpscale != nil {
		id := requestID(r)
		g.keepAsync(id, func() { g.KeepUpscale(id, jpg) })
	}
	b := out.Bounds()
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("X-Output-Width", strconv.Itoa(b.Dx()))
	w.Header().Set("X-Output-Height", strconv.Itoa(b.Dy()))
	w.Header().Set("X-Duration-Ms", strconv.FormatInt(duration.Milliseconds(), 10))
	w.Header().Set("Access-Control-Expose-Headers", "X-Output-Width,X-Output-Height,X-Duration-Ms")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(jpg)
}

// sseWriter writes server-sent events and flushes each one.
type sseWriter struct {
	w  io.Writer
	rc *http.ResponseController
}

func (s *sseWriter) send(event string, data any) error {
	payload, err := json.Marshal(data)
	if err != nil {
		return err
	}
	// A client that stops reading must not hold the engine: the write
	// fails after writeTimeout, which ends the generation.
	_ = s.rc.SetWriteDeadline(time.Now().Add(writeTimeout))
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", event, payload); err != nil {
		return err
	}
	return s.rc.Flush()
}

// maxPendingKeeps is how many Keep calls may run at once.
const maxPendingKeeps = 4

// keep runs Keep in the background, unless maxPendingKeeps calls are still
// running: then the copy is skipped with a warning, since waiting would
// delay the client's result and queueing would hold every image in memory.
func (g *Generation) keep(id string, img image.Image, pngData []byte, seed uint32) {
	g.keepAsync(id, func() { g.Keep(id, img, pngData, seed) })
}

// keepAsync runs save in the background within the limit on saves waiting
// at once, skipping it with a warning beyond that.
func (g *Generation) keepAsync(id string, save func()) {
	g.slotOnce.Do(g.initSlots)
	select {
	case g.keepSlots <- struct{}{}:
	default:
		g.Log.Warn("image copy skipped: earlier copies are still being saved", "id", id)
		return
	}
	g.keeping.Add(1)
	go func() {
		defer g.keeping.Done()
		defer func() { <-g.keepSlots }()
		save()
	}()
}

// WaitKept waits for running Keep calls, so a copy is not cut off when the
// program exits, or until ctx ends. Call it after the HTTP server has shut
// down, so no new calls start.
func (g *Generation) WaitKept(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		g.keeping.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *Generation) initSlots() {
	g.slot = make(chan struct{}, 1)
	g.keepSlots = make(chan struct{}, maxPendingKeeps)
}

// upscaleTimeout bounds one upscale: minutes on a slow GPU or the CPU for
// a large image, never an engine held forever.
const upscaleTimeout = 15 * time.Minute

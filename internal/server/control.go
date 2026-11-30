package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/olecve/dreambridge/internal/engine"
)

// Values from Local Dream's RemoteProtocol.kt.
const (
	appID           = "localdream"
	protocolVersion = 1
	// UpscalerModelID is the id /select reserves for upscaling; no model
	// may use it.
	UpscalerModelID = "__upscaler__"

	stateIdle     = "idle"
	stateStarting = "starting"
	stateRunning  = "running"
	stateError    = "error"
)

// Model describes the single model the adapter serves in the /models catalog.
type Model struct {
	ID             string
	Name           string
	Description    string
	IsSDXL         bool
	GenerationSize int
	Prompt         string
	NegativePrompt string
	Steps          int
	CFG            float64
	Scheduler      string
}

// Upscaler is one entry in the catalog's upscaler list. Path is echoed back
// by clients in the X-Upscaler-Path header.
type Upscaler struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

// Control serves the host-mode control port, compatible with Local Dream's. Clients use it to list
// models, pick one and poll until the backend is ready, then talk to the
// generation port.
type Control struct {
	Engine    engine.Engine
	Model     Model
	Upscalers []Upscaler
	Device    string
	Version   string
	Log       *slog.Logger
	// Events, if set, receives requests and model selections.
	Events Events
	// Others lists the models a client can switch to besides Model, like
	// the other installed models Local Dream lists. Nil turns switching off.
	Others func() []Model
	// SwitchTo starts the model with this id from Others, or the model in
	// use again. It can take
	// seconds, so /select runs it in the background; it must end with
	// SetModel on success.
	SwitchTo func(id string) error

	mu      sync.Mutex
	serving string // selected model id, empty when idle
	width   int
	height  int
	rev     uint64 // changes with every SetModel
	// switching is the id SwitchTo is starting; switchErr is why the last
	// switch to serving failed.
	switching string
	switchErr string
	// switchSeq counts selections, so a switch knows whether it is still
	// the newest, even when the same model was selected again.
	switchSeq uint64
	// switchMu runs switches one at a time, so an older one cannot start
	// its model after a newer one.
	switchMu sync.Mutex
}

func (c *Control) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/info", c.info) // any method, like Local Dream
	mux.HandleFunc("GET /models", c.models)
	mux.HandleFunc("POST /select", c.selectModel)
	mux.HandleFunc("GET /status", c.status)
	mux.HandleFunc("POST /stop", c.stop)
	return withRequestEvents("control", eventsOrNoop(c.Events), withCORS(mux))
}

func (c *Control) info(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"app": appID, "protocol": protocolVersion, "version": c.Version, "device": c.Device,
	})
}

// SetModel replaces the catalog's model, for example after the user picks
// another one. Clients must select it again, so the status goes back to idle,
// unless a client's /select is what started it. While a client's switch is
// still pending, an earlier model finishing does not clear that selection.
func (c *Control) SetModel(m Model, upscalers []Upscaler) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Model, c.Upscalers = m, upscalers
	switch c.switching {
	case m.ID:
		c.switching, c.switchErr = "", ""
	case "":
		c.serving, c.width, c.height = "", 0, 0
		c.switchErr = ""
	}
	c.rev++
}

// other returns the model with this id from Others.
func (c *Control) other(id string) (Model, bool) {
	if c.Others == nil || c.SwitchTo == nil {
		return Model{}, false
	}
	for _, m := range c.Others() {
		if m.ID == id {
			return m, true
		}
	}
	return Model{}, false
}

func (c *Control) model() Model {
	m, _ := c.catalog()
	return m
}

func (c *Control) catalog() (Model, []Upscaler) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Model, c.Upscalers
}

func (c *Control) models(w http.ResponseWriter, _ *http.Request) {
	m, upscalers := c.catalog()
	if upscalers == nil {
		upscalers = []Upscaler{}
	}
	list := []any{catalogEntry(m)}
	if c.Others != nil && c.SwitchTo != nil {
		seen := map[string]bool{m.ID: true}
		for _, o := range c.Others() {
			if !seen[o.ID] {
				seen[o.ID] = true
				list = append(list, catalogEntry(o))
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"use_img2img": true,
		"models":      list,
		"upscalers":   upscalers,
	})
}

// catalogEntry is one model in /models, in Local Dream's RemoteModelInfo.
func catalogEntry(m Model) map[string]any {
	return map[string]any{
		"id":              m.ID,
		"name":            m.Name,
		"description":     m.Description,
		"run_on_cpu":      false,
		"is_sdxl":         m.IsSDXL,
		"is_anima":        false,
		"dit_kind":        "",
		"is_custom":       true,
		"generation_size": m.GenerationSize,
		"defaults": map[string]any{
			"prompt":          m.Prompt,
			"negative_prompt": m.NegativePrompt,
			"steps":           m.Steps,
			"cfg":             m.CFG,
			"scheduler":       m.Scheduler,
		},
		// Empty: any size that is a multiple of 8 works.
		"resolutions": []any{},
	}
}

func (c *Control) selectModel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ModelID string `json:"model_id"`
		Width   int    `json:"width"`
		Height  int    `json:"height"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		c.Log.Warn("select rejected", "id", requestID(r), "reason", "invalid JSON: "+err.Error())
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	if body.Width == 0 {
		body.Width = 512
	}
	if body.Height == 0 {
		body.Height = 512
	}

	// Check and store under one lock, so a model switch cannot slip in
	// between and leave the old model selected. Only the selection is
	// stored: /status asks the engine on every call, so it moves from
	// starting to running when the model has loaded, and to error if
	// sd-server crashes later.
	c.mu.Lock()
	want := c.Model.ID
	// While another model is starting, the model in use is selected by
	// switching back to it, after the pending one.
	ok := (body.ModelID == want && c.switching == "") || body.ModelID == UpscalerModelID
	if ok {
		c.serving, c.width, c.height = body.ModelID, body.Width, body.Height
		c.switching, c.switchErr = "", ""
		c.switchSeq++
	}
	c.mu.Unlock()
	if !ok {
		// The model in use counts even when Others does not list it, for
		// example a -model file outside the models folders.
		_, found := c.other(body.ModelID)
		if body.ModelID == want && c.SwitchTo != nil {
			found = true
		}
		if found {
			c.switchModel(requestID(r), body.ModelID, body.Width, body.Height)
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
		c.Log.Warn("select rejected", "id", requestID(r), "reason", "unknown model", "model", body.ModelID, "serving", want)
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "model not found"})
		return
	}

	state, message := c.engineState(r.Context(), body.ModelID)
	var err error
	if state != stateRunning {
		err = errors.New(message)
	}
	eventsOrNoop(c.Events).ModelSelected(body.ModelID, body.Width, body.Height, err)
	c.Log.Info("model selected", "model", body.ModelID, "width", body.Width, "height", body.Height, "state", state)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// switchModel starts another model for a client, the way Local Dream starts
// the selected model: /select answers at once and /status reports starting
// until the model is ready, or the error.
func (c *Control) switchModel(rid, id string, width, height int) {
	c.mu.Lock()
	c.serving, c.width, c.height = id, width, height
	c.switching, c.switchErr = id, ""
	c.switchSeq++
	seq := c.switchSeq
	c.rev++
	c.mu.Unlock()
	c.Log.Info("switching models", "id", rid, "model", id, "width", width, "height", height)
	eventsOrNoop(c.Events).ModelSelected(id, width, height, nil)
	go func() {
		c.switchMu.Lock()
		defer c.switchMu.Unlock()
		c.mu.Lock()
		stale := c.switchSeq != seq
		c.mu.Unlock()
		if stale {
			return // a newer selection replaced it before it started
		}
		err := c.SwitchTo(id)
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.switchSeq != seq {
			return // a newer selection replaced it while it ran
		}
		c.switching = ""
		if err != nil {
			c.switchErr = err.Error()
			c.Log.Warn("model switch failed", "id", rid, "model", id, "err", err)
		}
		c.rev++
	}()
}

// engineState maps the engine's health to Local Dream's backend states.
func (c *Control) engineState(ctx context.Context, modelID string) (state, message string) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	err := c.Engine.Health(ctx)
	switch {
	case modelID == UpscalerModelID && err == nil && !engine.CanUpscale(c.Engine):
		return stateError, "upscaling is not supported by this engine"
	case err == nil:
		return stateRunning, ""
	case errors.Is(err, engine.ErrNotReady):
		return stateStarting, err.Error()
	default:
		return stateError, err.Error()
	}
}

func (c *Control) status(w http.ResponseWriter, r *http.Request) {
	var serving, state, message, errorID string
	var width, height int
	// The health check takes time; if the model changed meanwhile, the
	// answer would pair the old selection with the new engine, so try again.
	for attempt := 0; attempt < 3; attempt++ {
		c.mu.Lock()
		rev := c.rev
		serving, width, height = c.serving, c.width, c.height
		switching, switchErr := c.switching, c.switchErr
		c.mu.Unlock()

		state, message, errorID = stateIdle, "", ""
		switch {
		case serving != "" && switching == serving:
			state, message = stateStarting, "switching models"
		case serving != "" && switchErr != "":
			state, message, errorID = stateError, switchErr, serving
		case serving != "":
			state, message = c.engineState(r.Context(), serving)
			if state == stateError {
				errorID = serving
			}
		}
		c.mu.Lock()
		same := c.rev == rev && c.serving == serving
		c.mu.Unlock()
		if same {
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"serving_model_id": nullIfEmpty(serving),
		"state":            state,
		"message":          nullIfEmpty(message),
		"error_model_id":   nullIfEmpty(errorID),
		"width":            nullIfZero(width),
		"height":           nullIfZero(height),
	})
}

func (c *Control) stop(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ModelID string `json:"model_id"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body)

	c.mu.Lock()
	defer c.mu.Unlock()
	// Like Local Dream, ignore a late stop meant for an earlier selection.
	if body.ModelID != "" && body.ModelID != c.serving {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ignored": true})
		return
	}
	c.serving, c.width, c.height = "", 0, 0
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullIfZero(n int) any {
	if n == 0 {
		return nil
	}
	return n
}

package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"

	"github.com/olecve/dreambridge/internal/engine"
)

// Values from Local Dream's RemoteProtocol.kt.
const (
	appID           = "localdream"
	protocolVersion = 1
	upscalerModelID = "__upscaler__"

	stateIdle    = "idle"
	stateRunning = "running"
	stateError   = "error"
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

// Control serves Local Dream's host-mode control port. Clients use it to list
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

	mu      sync.Mutex
	serving string // model id, empty when idle
	state   string
	message string
	errorID string
	width   int
	height  int
}

func (c *Control) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/info", c.info) // any method, like Local Dream
	mux.HandleFunc("GET /models", c.models)
	mux.HandleFunc("POST /select", c.selectModel)
	mux.HandleFunc("GET /status", c.status)
	mux.HandleFunc("POST /stop", c.stop)
	return withCORS(withRequestEvents(eventsOrNoop(c.Events), mux))
}

func (c *Control) info(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"app": appID, "protocol": protocolVersion, "version": c.Version, "device": c.Device,
	})
}

// SetModel replaces the catalog's model, for example after the user picks
// another one. Clients must select it again, so the status goes back to idle.
func (c *Control) SetModel(m Model) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Model = m
	c.serving, c.state, c.message, c.errorID, c.width, c.height = "", stateIdle, "", "", 0, 0
}

func (c *Control) model() Model {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Model
}

func (c *Control) models(w http.ResponseWriter, _ *http.Request) {
	m := c.model()
	upscalers := c.Upscalers
	if upscalers == nil {
		upscalers = []Upscaler{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"use_img2img": true,
		"models": []any{map[string]any{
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
		}},
		"upscalers": upscalers,
	})
}

func (c *Control) selectModel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ModelID string `json:"model_id"`
		Width   int    `json:"width"`
		Height  int    `json:"height"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	if body.ModelID != c.model().ID && body.ModelID != upscalerModelID {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "model not found"})
		return
	}
	if body.Width == 0 {
		body.Width = 512
	}
	if body.Height == 0 {
		body.Height = 512
	}

	// The engine is already running, so "starting" is skipped: the backend is
	// ready as soon as its health check passes.
	err := c.Engine.Health(r.Context())

	eventsOrNoop(c.Events).ModelSelected(body.ModelID, body.Width, body.Height, err)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.serving, c.width, c.height = body.ModelID, body.Width, body.Height
	if err != nil {
		c.state, c.message, c.errorID = stateError, err.Error(), body.ModelID
		c.Log.Warn("select failed", "model", body.ModelID, "err", err)
	} else {
		c.state, c.message, c.errorID = stateRunning, "", ""
		c.Log.Info("model selected", "model", body.ModelID, "width", body.Width, "height", body.Height)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (c *Control) status(w http.ResponseWriter, _ *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.state
	if state == "" {
		state = stateIdle
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"serving_model_id": nullIfEmpty(c.serving),
		"state":            state,
		"message":          nullIfEmpty(c.message),
		"error_model_id":   nullIfEmpty(c.errorID),
		"width":            nullIfZero(c.width),
		"height":           nullIfZero(c.height),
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
	c.serving, c.state, c.message, c.errorID, c.width, c.height = "", stateIdle, "", "", 0, 0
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

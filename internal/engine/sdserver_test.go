package engine

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/olecve/dreambridge/internal/imageutil"
)

// mockSDServer imitates the parts of sd-server's A1111 API the engine uses.
type mockSDServer struct {
	mu          sync.Mutex
	lastBody    sdapiRequest
	lastPath    string
	step        atomic.Int32
	interrupted atomic.Bool
	models      string
	block       chan struct{} // when set, generation waits until closed or interrupted
	// progressDelay makes /progress slow; progressQuery records its last query.
	progressDelay time.Duration
	progressQuery atomic.Value
}

func (m *mockSDServer) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /sdapi/v1/sd-models", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(m.models))
	})
	gen := func(w http.ResponseWriter, r *http.Request) {
		var body sdapiRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		m.mu.Lock()
		m.lastBody, m.lastPath = body, r.URL.Path
		m.mu.Unlock()
		for i := 1; i <= body.Steps; i++ {
			if m.block != nil {
				select {
				case <-m.block:
				case <-r.Context().Done():
					return
				}
			}
			m.step.Store(int32(i))
			time.Sleep(15 * time.Millisecond)
		}
		img := image.NewNRGBA(image.Rect(0, 0, body.Width, body.Height))
		b64, _ := imageutil.EncodeBase64(img, imageutil.FormatPNG)
		json.NewEncoder(w).Encode(map[string]any{"images": []string{b64}})
	}
	mux.HandleFunc("POST /sdapi/v1/txt2img", gen)
	mux.HandleFunc("POST /sdapi/v1/img2img", gen)
	mux.HandleFunc("GET /sdapi/v1/progress", func(w http.ResponseWriter, r *http.Request) {
		m.progressQuery.Store(r.URL.RawQuery)
		if m.progressDelay > 0 {
			select {
			case <-time.After(m.progressDelay):
			case <-r.Context().Done():
				return
			}
		}
		json.NewEncoder(w).Encode(map[string]any{
			"state":         map[string]int{"sampling_step": int(m.step.Load()), "sampling_steps": 5},
			"current_image": nil,
		})
	})
	mux.HandleFunc("POST /sdapi/v1/interrupt", func(w http.ResponseWriter, r *http.Request) {
		m.interrupted.Store(true)
		w.Write([]byte("{}"))
	})
	return mux
}

func newMock(t *testing.T) (*mockSDServer, *SDServer) {
	m := &mockSDServer{models: `[{"title":"sdxs"}]`}
	srv := httptest.NewServer(m.handler(t))
	t.Cleanup(srv.Close)
	return m, &SDServer{BaseURL: srv.URL, PollInterval: 5 * time.Millisecond}
}

func TestSDServerTxt2Img(t *testing.T) {
	m, e := newMock(t)
	req := Request{Prompt: "a cat", NegativePrompt: "blurry", Steps: 5, CFG: 6.5, Seed: 7, Width: 64, Height: 32, Scheduler: "euler_a_karras"}
	var last int
	res, err := e.Generate(context.Background(), req, func(step, total int, _ image.Image) error {
		if step < last {
			t.Errorf("progress went back: %d after %d", step, last)
		}
		last = step
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if last != 5 {
		t.Fatalf("last progress step = %d, want 5", last)
	}
	if b := res.Image.Bounds(); b.Dx() != 64 || b.Dy() != 32 || res.Seed != 7 {
		t.Fatalf("result %v seed %d", b, res.Seed)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	got := m.lastBody
	if m.lastPath != "/sdapi/v1/txt2img" || got.Prompt != "a cat" || got.NegativePrompt != "blurry" ||
		got.CFGScale != 6.5 || got.Seed != 7 || got.SamplerName != "euler_a" || got.Scheduler != "karras" {
		t.Fatalf("unexpected request %s %+v", m.lastPath, got)
	}
}

func TestSDServerImg2ImgSendsImageMaskAndStrength(t *testing.T) {
	m, e := newMock(t)
	img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	req := Request{Prompt: "x", Steps: 2, Width: 16, Height: 16, InitImage: img, Mask: img, DenoiseStrength: 0.4}
	if _, err := e.Generate(context.Background(), req, func(int, int, image.Image) error { return nil }); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lastPath != "/sdapi/v1/img2img" || len(m.lastBody.InitImages) != 1 || m.lastBody.Mask == "" ||
		m.lastBody.DenoisingStrength == nil || *m.lastBody.DenoisingStrength != 0.4 {
		t.Fatalf("unexpected img2img request %s %+v", m.lastPath, m.lastBody)
	}
}

func TestSDServerCancelInterrupts(t *testing.T) {
	m, e := newMock(t)
	m.block = make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()
	_, err := e.Generate(ctx, Request{Prompt: "x", Steps: 5, Width: 8, Height: 8}, func(int, int, image.Image) error { return nil })
	if err == nil {
		t.Fatal("expected cancellation error")
	}
	if !m.interrupted.Load() {
		t.Fatal("sd-server was not interrupted")
	}
}

func TestSDServerHealth(t *testing.T) {
	m, e := newMock(t)
	if err := e.Health(context.Background()); err != nil {
		t.Fatalf("healthy server: %v", err)
	}
	m.models = `[]`
	if err := e.Health(context.Background()); err == nil {
		t.Fatal("expected error with no models")
	}
	bad := &SDServer{BaseURL: "http://127.0.0.1:1"}
	if err := bad.Health(context.Background()); err == nil {
		t.Fatal("expected error for unreachable server")
	}
}

func TestMapScheduler(t *testing.T) {
	cases := map[string][2]string{
		"dpm":            {"dpm++2m", ""},
		"dpm_karras":     {"dpm++2m", "karras"},
		"euler_a":        {"euler_a", ""},
		"euler_a_karras": {"euler_a", "karras"},
		"euler":          {"euler", ""},
		"lcm":            {"lcm", ""},
		"dpm_sde_karras": {"dpm++2m_sde", "karras"},
		"unknown":        {"dpm++2m", ""},
	}
	for in, want := range cases {
		s, sch := MapScheduler(in)
		if s != want[0] || sch != want[1] {
			t.Errorf("MapScheduler(%q) = %q, %q; want %q, %q", in, s, sch, want[0], want[1])
		}
	}
}

func TestSDServerSlowProgressDoesNotDelayResult(t *testing.T) {
	m, e := newMock(t)
	m.progressDelay = 5 * time.Second
	start := time.Now()
	_, err := e.Generate(context.Background(), Request{Prompt: "x", Steps: 3, Width: 8, Height: 8}, func(int, int, image.Image) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("result took %s: a slow /progress delayed it", took)
	}
	if q, _ := m.progressQuery.Load().(string); !strings.Contains(q, "skip_current_image=true") {
		t.Fatalf("progress query %q should skip the preview image", q)
	}
}

func TestSDServerHealthSeparatesStartingFromFailures(t *testing.T) {
	ctx := context.Background()
	serve := func(status int, body string) *SDServer {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		return &SDServer{BaseURL: srv.URL}
	}

	// Still starting: nothing listens yet, or no model loaded yet, or 503.
	for name, e := range map[string]*SDServer{
		"unreachable": {BaseURL: "http://127.0.0.1:1"},
		"no models":   serve(200, `[]`),
		"503":         serve(503, `{}`),
	} {
		if err := e.Health(ctx); !errors.Is(err, ErrNotReady) {
			t.Errorf("%s: %v, want not ready", name, err)
		}
	}

	// Failures that will not clear by themselves.
	for name, e := range map[string]*SDServer{
		"401":        serve(401, `{"error":"no"}`),
		"web page":   serve(200, `<html>hello</html>`),
		"not a list": serve(200, `{"models":1}`),
	} {
		err := e.Health(ctx)
		if err == nil || errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "-sd-url") {
			t.Errorf("%s: %v, want a failure that names -sd-url", name, err)
		}
	}

	// Ready once, then gone: a failure, not "starting" again.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`[{"title":"m"}]`)) }))
	e := &SDServer{BaseURL: srv.URL}
	if err := e.Health(ctx); err != nil {
		t.Fatal(err)
	}
	srv.Close()
	if err := e.Health(ctx); err == nil || errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "stopped answering") {
		t.Fatalf("after losing contact: %v", err)
	}
}

func TestSDServerSendsTheChosenLoRAs(t *testing.T) {
	m, e := newMock(t)
	noProgress := func(int, int, image.Image) error { return nil }
	if _, err := e.Generate(context.Background(), Request{Prompt: "a cat", Steps: 1, Width: 8, Height: 8}, noProgress); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	if m.lastBody.LoRA != nil {
		t.Fatalf("no LoRAs chosen, sent %+v", m.lastBody.LoRA)
	}
	m.mu.Unlock()

	e.LoRAs = func(string) []LoRA { return []LoRA{{Path: "pixel-art-xl.safetensors", Multiplier: 0.8}} }
	if _, err := e.Generate(context.Background(), Request{Prompt: "a cat", Steps: 1, Width: 8, Height: 8}, noProgress); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.lastBody.LoRA) != 1 || m.lastBody.LoRA[0] != (LoRA{"pixel-art-xl.safetensors", 0.8}) {
		t.Fatalf("lora = %+v", m.lastBody.LoRA)
	}
}

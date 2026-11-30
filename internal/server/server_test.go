package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/olecve/dreambridge/internal/engine"
	"github.com/olecve/dreambridge/internal/imageutil"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func newGen(t *testing.T, e engine.Engine) *httptest.Server {
	return newGenWith(t, &Generation{Engine: e, Log: quiet})
}

func newGenWith(t *testing.T, g *Generation) *httptest.Server {
	return newServer(t, g.Handler())
}

func newServer(t *testing.T, h http.Handler) *httptest.Server {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

type event struct {
	name string
	data map[string]any
}

// readEvents parses a text/event-stream body.
func readEvents(t *testing.T, r io.Reader) []event {
	t.Helper()
	var out []event
	var cur event
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			cur.name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &cur.data); err != nil {
				t.Fatalf("bad event data: %v", err)
			}
		case line == "":
			out = append(out, cur)
			cur = event{}
		}
	}
	return out
}

func post(t *testing.T, url, body string) *http.Response {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestGenerateStreamsProgressAndRawResult(t *testing.T) {
	srv := newGen(t, &engine.Fake{})
	resp := post(t, srv.URL+"/generate", `{"prompt":"a knight","steps":3,"seed":5,"width":96,"height":64,
		"show_diffusion_process":true,"preview_format":"jpeg"}`)
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type = %q", ct)
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatal("missing CORS header")
	}
	evs := readEvents(t, resp.Body)
	if len(evs) != 4 {
		t.Fatalf("got %d events, want 3 progress + complete: %+v", len(evs), evs)
	}
	for i, ev := range evs[:3] {
		if ev.name != "progress" || ev.data["step"] != float64(i+1) || ev.data["total_steps"] != float64(3) {
			t.Fatalf("event %d = %+v", i, ev)
		}
	}
	if evs[0].data["format"] != "jpeg" || evs[0].data["image"] == nil {
		t.Fatalf("expected a jpeg preview on step 1: %+v", evs[0].data)
	}
	done := evs[3]
	if done.name != "complete" || done.data["format"] != "raw" || done.data["seed"] != float64(5) ||
		done.data["width"] != float64(96) || done.data["height"] != float64(64) || done.data["channels"] != float64(3) {
		t.Fatalf("complete = %+v", done.data)
	}
	raw, err := base64.StdEncoding.DecodeString(done.data["image"].(string))
	if err != nil || len(raw) != 96*64*3 {
		t.Fatalf("raw image: %d bytes, err %v", len(raw), err)
	}
}

func TestGeneratePNGOutputAndSizeField(t *testing.T) {
	srv := newGen(t, &engine.Fake{})
	evs := readEvents(t, post(t, srv.URL+"/generate", `{"prompt":"x","steps":1,"size":128,"output_format":"png"}`).Body)
	done := evs[len(evs)-1]
	img, err := imageutil.DecodeBase64(done.data["image"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 128 || b.Dy() != 128 {
		t.Fatalf("size = %v", b)
	}
}

func TestGenerateImg2ImgWithMask(t *testing.T) {
	srv := newGen(t, &engine.Fake{})
	src, _ := imageutil.EncodeBase64(image.NewNRGBA(image.Rect(0, 0, 100, 50)), imageutil.FormatPNG)
	body, _ := json.Marshal(map[string]any{
		"prompt": "x", "steps": 2, "width": 64, "height": 64, "image": src, "mask": "data:image/png;base64," + src,
		"denoise_strength": 0.3,
	})
	evs := readEvents(t, post(t, srv.URL+"/generate", string(body)).Body)
	if last := evs[len(evs)-1]; last.name != "complete" {
		t.Fatalf("last event = %+v", last)
	}
}

func TestGenerateErrors(t *testing.T) {
	srv := newGen(t, &engine.Fake{})
	cases := map[string]string{
		`{`:                           "Invalid JSON",
		`{"steps":3}`:                 "Missing 'prompt'",
		`{"prompt":"x","width":100}`:  "multiples of 8",
		`{"prompt":"x","mask":"abc"}`: "mask requires image",
		`{"prompt":"x","reference_images":["a"]}`:   "reference editing not available",
		`{"prompt":"x","ultrafix":true}`:            "ultrafix",
		`{"prompt":"x","image":"bm90IGFuIGltYWdl"}`: "Err proc img",
	}
	for body, want := range cases {
		resp := post(t, srv.URL+"/generate", body)
		var e struct {
			Error struct{ Message, Type string }
		}
		json.NewDecoder(resp.Body).Decode(&e)
		if resp.StatusCode != 400 || !strings.Contains(e.Error.Message, want) || e.Error.Type != "request_error" {
			t.Errorf("%s: status %d, error %+v; want 400 containing %q", body, resp.StatusCode, e.Error, want)
		}
	}
}

type failingEngine struct{ *engine.Fake }

func (failingEngine) Generate(context.Context, engine.Request, engine.ProgressFunc) (engine.Result, error) {
	return engine.Result{}, io.ErrUnexpectedEOF
}

func (failingEngine) Health(context.Context) error { return io.ErrUnexpectedEOF }

func TestGenerateEngineFailureSendsErrorEvent(t *testing.T) {
	srv := newGen(t, failingEngine{&engine.Fake{}})
	evs := readEvents(t, post(t, srv.URL+"/generate", `{"prompt":"x"}`).Body)
	if len(evs) != 1 || evs[0].name != "error" || evs[0].data["type"] != "error" {
		t.Fatalf("events = %+v", evs)
	}
}

func TestGenerateClientDisconnectStopsEngine(t *testing.T) {
	fake := &engine.Fake{StepDelay: 20 * time.Millisecond}
	srv := newGen(t, fake)
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/generate", strings.NewReader(`{"prompt":"x","steps":1000}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	bufio.NewReader(resp.Body).ReadString('\n') // wait for the first event
	cancel()
	resp.Body.Close()

	// The generation lock is released only when the engine stops. A second
	// request completing quickly proves the 1000-step job was aborted.
	start := time.Now()
	evs := readEvents(t, post(t, srv.URL+"/generate", `{"prompt":"y","steps":1}`).Body)
	if evs[len(evs)-1].name != "complete" || time.Since(start) > 5*time.Second {
		t.Fatalf("second request: %+v after %v", evs, time.Since(start))
	}
}

func TestHealth(t *testing.T) {
	ok := newGen(t, &engine.Fake{})
	if resp, _ := http.Get(ok.URL + "/health"); resp.StatusCode != 200 {
		t.Fatalf("healthy status = %d", resp.StatusCode)
	}
	bad := newGen(t, failingEngine{&engine.Fake{}})
	if resp, _ := http.Get(bad.URL + "/health"); resp.StatusCode != 503 {
		t.Fatalf("unhealthy status = %d", resp.StatusCode)
	}
}

func TestPreflight(t *testing.T) {
	srv := newGen(t, &engine.Fake{})
	req, _ := http.NewRequest("OPTIONS", srv.URL+"/generate", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 204 || resp.Header.Get("Access-Control-Allow-Methods") == "" {
		t.Fatalf("preflight: %d %v", resp.StatusCode, resp.Header)
	}
}

func TestTokenize(t *testing.T) {
	srv := newGen(t, &engine.Fake{})
	var out map[string]any
	json.NewDecoder(post(t, srv.URL+"/tokenize", `{"prompt":"a red cat, 4k"}`).Body).Decode(&out)
	// a, red, cat, ",", 4, k + BOS + EOS
	if out["count"] != float64(8) || out["max_length"] != float64(0) || out["overflow_offset"] != float64(-1) {
		t.Fatalf("tokenize = %+v", out)
	}
}

func TestUpscale(t *testing.T) {
	srv := newGen(t, &engine.Fake{})
	req, _ := http.NewRequest("POST", srv.URL+"/upscale", bytes.NewReader(make([]byte, 10*6*3)))
	req.Header.Set("X-Image-Width", "10")
	req.Header.Set("X-Image-Height", "6")
	req.Header.Set("X-Upscaler-Path", "fake-4x")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("X-Output-Width") != "40" || resp.Header.Get("X-Output-Height") != "24" {
		t.Fatalf("upscale: %d %v", resp.StatusCode, resp.Header)
	}
	if _, err := jpeg.Decode(resp.Body); err != nil {
		t.Fatalf("not a JPEG: %v", err)
	}

	req, _ = http.NewRequest("POST", srv.URL+"/upscale", bytes.NewReader(make([]byte, 5)))
	req.Header.Set("X-Image-Width", "10")
	req.Header.Set("X-Image-Height", "6")
	req.Header.Set("X-Upscaler-Path", "fake-4x")
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != 400 {
		t.Fatalf("size mismatch status = %d", resp.StatusCode)
	}
}

func TestUpscaleNotSupported(t *testing.T) {
	srv := newGen(t, &engine.SDServer{BaseURL: "http://127.0.0.1:1"})
	req, _ := http.NewRequest("POST", srv.URL+"/upscale", bytes.NewReader(make([]byte, 2*2*3)))
	req.Header.Set("X-Image-Width", "2")
	req.Header.Set("X-Image-Height", "2")
	req.Header.Set("X-Upscaler-Path", "x")
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != 501 {
		t.Fatalf("status = %d, want 501", resp.StatusCode)
	}
}

func TestPauseStopsRunningGenerationAndRejectsQueued(t *testing.T) {
	sw := &engine.Switch{}
	sw.Set(&engine.Fake{StepDelay: 20 * time.Millisecond}, nil)
	g := &Generation{Engine: sw, Log: quiet}
	srv := newGenWith(t, g)

	// A long generation that is running, and a second one queued behind it.
	running := make(chan []event, 1)
	go func() {
		running <- readEvents(t, post(t, srv.URL+"/generate", `{"prompt":"a","steps":150}`).Body)
	}()
	time.Sleep(150 * time.Millisecond)
	queued := make(chan []event, 1)
	go func() {
		queued <- readEvents(t, post(t, srv.URL+"/generate", `{"prompt":"b","steps":1}`).Body)
	}()
	time.Sleep(100 * time.Millisecond)

	// Switch models the way the bridge does.
	resume := g.Pause()
	sw.Set(&engine.Fake{}, nil)
	resume()

	for name, ch := range map[string]chan []event{"running": running, "queued": queued} {
		select {
		case evs := <-ch:
			if len(evs) == 0 {
				t.Errorf("%s request got no events", name)
				continue
			}
			last := evs[len(evs)-1]
			if last.name != "error" || !strings.Contains(last.data["message"].(string), "model was changed") {
				t.Errorf("%s request ended with %+v", name, last)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s request did not end", name)
		}
	}

	// New requests run on the new model.
	evs := readEvents(t, post(t, srv.URL+"/generate", `{"prompt":"c","steps":1}`).Body)
	if evs[len(evs)-1].name != "complete" {
		t.Fatalf("request after the switch: %+v", evs[len(evs)-1])
	}
}

// countingEngine counts Generate calls by prompt.
type countingEngine struct {
	engine.Fake
	mu    sync.Mutex
	calls map[string]int
}

func (c *countingEngine) Generate(ctx context.Context, req engine.Request, p engine.ProgressFunc) (engine.Result, error) {
	c.mu.Lock()
	c.calls[req.Prompt]++
	c.mu.Unlock()
	return c.Fake.Generate(ctx, req, p)
}

func TestAbandonedQueuedRequestNeverRuns(t *testing.T) {
	eng := &countingEngine{Fake: engine.Fake{StepDelay: 20 * time.Millisecond}, calls: map[string]int{}}
	queued := make(chan struct{}, 2)
	g := &Generation{Engine: eng, Log: quiet, queuedHook: func() { queued <- struct{}{} }}
	srv := newGenWith(t, g)

	first := make(chan []event, 1)
	go func() { first <- readEvents(t, post(t, srv.URL+"/generate", `{"prompt":"first","steps":15}`).Body) }()
	<-queued // the first request takes the engine
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		eng.mu.Lock()
		running := eng.calls["first"] == 1
		eng.mu.Unlock()
		if running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the first request did not start")
		}
	}

	// Queue a second request, and hang up only once it really waits.
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/generate", strings.NewReader(`{"prompt":"abandoned","steps":1}`))
	go func() {
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	<-queued
	cancel()

	if evs := <-first; evs[len(evs)-1].name != "complete" {
		t.Fatalf("first request: %+v", evs[len(evs)-1])
	}
	time.Sleep(100 * time.Millisecond)
	eng.mu.Lock()
	defer eng.mu.Unlock()
	if eng.calls["abandoned"] != 0 {
		t.Fatalf("the abandoned request ran %d times", eng.calls["abandoned"])
	}
}

func TestAspectTargetSizeMatchesLocalDream(t *testing.T) {
	cases := map[string][3]int{ // ratio → w, h, ok
		"16:9": {1024, 576, 1}, "9:16": {576, 1024, 1}, "3:2": {1024, 680, 1}, "2:3": {680, 1024, 1},
		"4:3": {1024, 768, 1}, "1:1": {0, 0, 0}, "": {0, 0, 0}, "abc": {0, 0, 0}, "0:5": {0, 0, 0}, "16:x": {0, 0, 0},
	}
	for ratio, want := range cases {
		w, h, ok := aspectTargetSize(ratio, 1024)
		if w != want[0] || h != want[1] || ok != (want[2] == 1) {
			t.Errorf("%q: got %d×%d %v, want %d×%d %v", ratio, w, h, ok, want[0], want[1], want[2] == 1)
		}
	}
}

func TestGenerateAppliesAspectRatioOnlyForSDXL(t *testing.T) {
	body := `{"prompt":"x","steps":1,"width":1024,"height":1024,"aspect_ratio":"16:9"}`
	for name, sdxl := range map[string]bool{"sdxl": true, "sd1.5": false} {
		srv := newGenWith(t, &Generation{Engine: &engine.Fake{}, Log: quiet, FixedCanvas: func() bool { return sdxl }})
		evs := readEvents(t, post(t, srv.URL+"/generate", body).Body)
		done := evs[len(evs)-1].data
		wantH := 1024.0
		if sdxl {
			wantH = 576
		}
		if done["width"] != 1024.0 || done["height"] != wantH {
			t.Errorf("%s: result %v×%v, want 1024×%v", name, done["width"], done["height"], wantH)
		}
	}
}

func TestSettingsWarnings(t *testing.T) {
	sdxs := ModelProfile{OneStep: true, NativeSize: 512}
	sdxl := ModelProfile{NativeSize: 1024}
	sd15 := ModelProfile{NativeSize: 512}
	cases := []struct {
		p    ModelProfile
		r    engine.Request
		want string // part of the only warning, "" for none
	}{
		{sdxs, engine.Request{Steps: 1, CFG: 1, Width: 512, Height: 512}, ""},
		{sdxs, engine.Request{Steps: 20, CFG: 7, Width: 512, Height: 512}, "one-step model"},
		{sdxl, engine.Request{Steps: 25, CFG: 6, Width: 1024, Height: 576}, ""},
		{sdxl, engine.Request{Steps: 25, CFG: 6, Width: 512, Height: 512}, "SDXL works best"},
		{sd15, engine.Request{Steps: 20, CFG: 7, Width: 512, Height: 768}, ""},
		{sd15, engine.Request{Steps: 20, CFG: 7, Width: 1536, Height: 1024}, "trained at 512"},
		{ModelProfile{}, engine.Request{Steps: 50, CFG: 20, Width: 2048, Height: 2048}, ""},
	}
	for _, c := range cases {
		got := settingsWarnings(c.p, c.r)
		if (c.want == "" && len(got) != 0) || (c.want != "" && (len(got) != 1 || !strings.Contains(got[0], c.want))) {
			t.Errorf("%+v %+v: got %q, want %q", c.p, c.r, got, c.want)
		}
	}
}

func TestGenerateReportsSettingsWarnings(t *testing.T) {
	rec := &recorder{}
	g := &Generation{Engine: &engine.Fake{}, Log: quiet, Events: rec,
		Profile: func() ModelProfile { return ModelProfile{OneStep: true, NativeSize: 512} }}
	srv := newGenWith(t, g)
	evs := readEvents(t, post(t, srv.URL+"/generate", `{"prompt":"x","steps":20,"cfg":7}`).Body)
	if evs[len(evs)-1].name != "complete" {
		t.Fatal("a warning must not stop the request")
	}
	if !strings.Contains(rec.all(), "warning this is a one-step model") {
		t.Fatalf("events:\n%s", rec.all())
	}
}

func TestQueuedUpscaleRejectedAfterModelSwitch(t *testing.T) {
	sw := &engine.Switch{}
	sw.Set(&engine.Fake{}, nil)
	g := &Generation{Engine: sw, Log: quiet}
	srv := newGenWith(t, g)

	resume := g.Pause() // a switch is in progress
	result := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest("POST", srv.URL+"/upscale", bytes.NewReader(make([]byte, 4*4*3)))
		req.Header.Set("X-Image-Width", "4")
		req.Header.Set("X-Image-Height", "4")
		req.Header.Set("X-Upscaler-Path", "x")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			result <- 0
			return
		}
		resp.Body.Close()
		result <- resp.StatusCode
	}()
	time.Sleep(150 * time.Millisecond) // the upscale is queued behind the switch
	sw.Set(&engine.Fake{}, nil)
	resume()

	if code := <-result; code != http.StatusConflict {
		t.Fatalf("queued upscale got %d, want 409", code)
	}
}

func TestAcquireNeverSucceedsForACancelledRequest(t *testing.T) {
	g := &Generation{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for i := 0; i < 200; i++ { // both select cases are ready; without the check about half succeed
		if err := g.acquire(ctx); err == nil {
			t.Fatalf("attempt %d: acquire succeeded for a cancelled request", i)
		}
	}
	if err := g.acquire(context.Background()); err != nil {
		t.Fatalf("the slot was not given back: %v", err)
	}
}

func TestSDXLAlwaysUsesTheFixedCanvas(t *testing.T) {
	srv := newGenWith(t, &Generation{Engine: &engine.Fake{}, Log: quiet, FixedCanvas: func() bool { return true }})
	for body, want := range map[string][2]float64{
		`{"prompt":"x","steps":1,"size":512,"aspect_ratio":"1:1"}`:                {1024, 1024},
		`{"prompt":"x","steps":1,"width":512,"height":768}`:                       {1024, 1024},
		`{"prompt":"x","steps":1,"size":512,"aspect_ratio":"bad"}`:                {1024, 1024},
		`{"prompt":"x","steps":1,"width":640,"height":640,"aspect_ratio":"9:16"}`: {576, 1024},
	} {
		evs := readEvents(t, post(t, srv.URL+"/generate", body).Body)
		done := evs[len(evs)-1].data
		if done["width"] != want[0] || done["height"] != want[1] {
			t.Errorf("%s: %v×%v, want %v×%v", body, done["width"], done["height"], want[0], want[1])
		}
	}
}

func TestGenerationLogsMilestones(t *testing.T) {
	var logs strings.Builder
	var mu sync.Mutex
	w := writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return logs.Write(p) })
	srv := newGenWith(t, &Generation{Engine: &engine.Fake{}, Log: slog.New(slog.NewTextHandler(w, nil))})
	readEvents(t, post(t, srv.URL+"/generate", `{"prompt":"x","steps":8,"width":64,"height":64}`).Body)
	mu.Lock()
	defer mu.Unlock()
	l := logs.String()
	for _, want := range []string{"step=2 total=8", "step=4 total=8", "step=6 total=8", `msg="sending result"`, `msg="generation started" id=`} {
		if !strings.Contains(l, want) {
			t.Errorf("log missing %q:\n%s", want, l)
		}
	}
	if strings.Contains(l, "step=8 total=8") {
		t.Error("the last step is logged as done, not as a milestone")
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// failCompleteWriter is a response that breaks when the result is sent, as
// when the client hangs up at the last moment.
type failCompleteWriter struct {
	h    http.Header
	code int
}

func (f *failCompleteWriter) Header() http.Header { return f.h }
func (f *failCompleteWriter) WriteHeader(c int)   { f.code = c }
func (f *failCompleteWriter) Flush()              {}
func (f *failCompleteWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "event: complete") {
		return 0, errors.New("connection reset")
	}
	return len(p), nil
}

func TestUndeliveredResultIsLoggedAsFailed(t *testing.T) {
	var logs strings.Builder
	var mu sync.Mutex
	lw := writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return logs.Write(p) })
	g := &Generation{Engine: &engine.Fake{}, Log: slog.New(slog.NewTextHandler(lw, nil))}
	req := httptest.NewRequest("POST", "/generate", strings.NewReader(`{"prompt":"x","steps":2,"width":64,"height":64}`))
	g.Handler().ServeHTTP(&failCompleteWriter{h: http.Header{}}, req)
	mu.Lock()
	defer mu.Unlock()
	l := logs.String()
	if !strings.Contains(l, `msg="generation failed"`) || !strings.Contains(l, "before the result was sent") || strings.Contains(l, `msg="generation done"`) {
		t.Fatalf("log:\n%s", l)
	}
}

// stallingUpscaler is an engine whose upscale runs until its context ends.
type stallingUpscaler struct {
	*engine.Fake
	started chan struct{}
}

func (s stallingUpscaler) Upscale(ctx context.Context, _ image.Image, _ string) (image.Image, error) {
	close(s.started)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestPauseStopsARunningUpscale(t *testing.T) {
	e := stallingUpscaler{&engine.Fake{}, make(chan struct{})}
	g := &Generation{Engine: e, Log: quiet}
	srv := newGenWith(t, g)
	done := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/upscale", bytes.NewReader(make([]byte, 2*2*3)))
		req.Header.Set("X-Image-Width", "2")
		req.Header.Set("X-Image-Height", "2")
		req.Header.Set("X-Upscaler-Path", "x")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			done <- 0
			return
		}
		resp.Body.Close()
		done <- resp.StatusCode
	}()
	<-e.started
	paused := make(chan func(), 1)
	go func() { paused <- g.Pause() }()
	select {
	case resume := <-paused:
		resume()
	case <-time.After(5 * time.Second):
		t.Fatal("Pause waited for a stalled upscale")
	}
	if code := <-done; code != http.StatusInternalServerError {
		t.Fatalf("stopped upscale: HTTP %d", code)
	}
}

type upscaleFailureRecorder struct {
	NoEvents
	mu  sync.Mutex
	ids []string
}

func (u *upscaleFailureRecorder) UpscaleFailed(id string, err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.ids = append(u.ids, id+": "+err.Error())
}

type brokenUpscaler struct{ *engine.Fake }

func (brokenUpscaler) Upscale(context.Context, image.Image, string) (image.Image, error) {
	return nil, errors.New("upscaler loading failed")
}

func TestUpscaleFailuresReachEvents(t *testing.T) {
	rec := &upscaleFailureRecorder{}
	srv := newGenWith(t, &Generation{Engine: brokenUpscaler{&engine.Fake{}}, Log: quiet, Events: rec})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/upscale", bytes.NewReader(make([]byte, 2*2*3)))
	req.Header.Set("X-Image-Width", "2")
	req.Header.Set("X-Image-Height", "2")
	req.Header.Set("X-Upscaler-Path", "x")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if resp.StatusCode != 500 || len(rec.ids) != 1 || !strings.HasPrefix(rec.ids[0], "r") || !strings.Contains(rec.ids[0], "upscaler loading failed") {
		t.Fatalf("HTTP %d, failures %v", resp.StatusCode, rec.ids)
	}
}

func TestKeepUpscaleGetsTheJPEGSent(t *testing.T) {
	got := make(chan []byte, 1)
	g := &Generation{Engine: &engine.Fake{}, Log: quiet, KeepUpscale: func(id string, jpg []byte) {
		if !strings.HasPrefix(id, "r") {
			t.Errorf("no request id: %q", id)
		}
		got <- jpg
	}}
	srv := newGenWith(t, g)
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/upscale", bytes.NewReader(make([]byte, 4*3*3)))
	req.Header.Set("X-Image-Width", "4")
	req.Header.Set("X-Image-Height", "3")
	req.Header.Set("X-Upscaler-Path", "fake-4x")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	sent, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	select {
	case jpg := <-got:
		if !bytes.Equal(jpg, sent) {
			t.Fatal("the copy differs from the JPEG sent")
		}
		if _, err := jpeg.Decode(bytes.NewReader(jpg)); err != nil {
			t.Fatalf("not a JPEG: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("KeepUpscale was not called")
	}
	if err := g.WaitKept(context.Background()); err != nil {
		t.Fatal(err)
	}
}

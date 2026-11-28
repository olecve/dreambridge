package server

import (
	"context"
	"fmt"
	"image"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/olecve/dreambridge/internal/engine"
)

type recorder struct {
	mu     sync.Mutex
	events []string
}

func (r *recorder) add(format string, a ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, fmt.Sprintf(format, a...))
}

func (r *recorder) all() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.events, "\n")
}

func (r *recorder) Request(i RequestInfo) {
	r.add("request %s %s %s %d %s", i.RemoteIP, i.Method, i.Path, i.Status, i.Outcome)
	if !strings.HasPrefix(i.ID, "r") {
		r.add("bad id %q", i.ID)
	}
}
func (r *recorder) ModelSelected(id string, w, h int, err error) {
	r.add("select %s %dx%d %v", id, w, h, err)
}
func (r *recorder) GenerateStart(p string, w, h, steps int) {
	r.add("start %q %dx%d %d", p, w, h, steps)
}
func (r *recorder) GenerateProgress(step, total int) { r.add("progress %d/%d", step, total) }
func (r *recorder) SettingsWarning(msg string)       { r.add("warning %s", msg) }

func (r *recorder) GenerateDone(_ Timing, err error) {
	r.add("done %v", err)
}

func TestGenerationReportsEvents(t *testing.T) {
	rec := &recorder{}
	srv := newGenWith(t, &Generation{Engine: &engine.Fake{}, Log: quiet, Events: rec})
	readEvents(t, post(t, srv.URL+"/generate", `{"prompt":"fox","steps":2,"width":64,"height":64}`).Body)
	post(t, srv.URL+"/generate", `{}`) // 400: no generation events, one request event
	got := rec.all()
	for _, want := range []string{
		`start "fox" 64x64 2`, "progress 1/2", "progress 2/2", "done <nil>",
		"request 127.0.0.1 POST /generate 200", "request 127.0.0.1 POST /generate 400",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestControlReportsSelect(t *testing.T) {
	rec := &recorder{}
	c := &Control{Engine: &engine.Fake{}, Model: Model{ID: "fake"}, Log: quiet, Events: rec}
	srv := newServer(t, c.Handler())
	post(t, srv.URL+"/select", `{"model_id":"fake","width":768,"height":512}`)
	if got := rec.all(); !strings.Contains(got, "select fake 768x512 <nil>") || !strings.Contains(got, "POST /select 200") {
		t.Fatalf("events:\n%s", got)
	}
}

func TestRequestOutcomesAndLogs(t *testing.T) {
	rec := &recorder{}
	var logs strings.Builder
	g := &Generation{Engine: failingEngine{&engine.Fake{}}, Log: slog.New(slog.NewTextHandler(&logs, nil)), Events: rec}
	srv := newGenWith(t, g)

	// Fails after the stream started: status 200, outcome failed.
	readEvents(t, post(t, srv.URL+"/generate", `{"prompt":"secret prompt words","steps":1}`).Body)
	// Rejected before the stream: logged with the reason.
	post(t, srv.URL+"/generate", `{"prompt":"x","width":100}`)

	got := rec.all()
	if !strings.Contains(got, "POST /generate 200 failed: unexpected EOF") || !strings.Contains(got, "POST /generate 400") {
		t.Fatalf("events:\n%s", got)
	}
	if strings.Contains(got, "bad id") {
		t.Fatalf("request without an id:\n%s", got)
	}
	l := logs.String()
	if !strings.Contains(l, `msg="generate rejected"`) || !strings.Contains(l, "multiples of 8") || !regexp.MustCompile(`id=r\d+`).MatchString(l) {
		t.Fatalf("log:\n%s", l)
	}
	if strings.Contains(l, "secret prompt words") {
		t.Fatalf("the prompt was logged:\n%s", l)
	}
}

// listenerRecorder keeps request infos as they are.
type listenerRecorder struct {
	NoEvents
	mu   sync.Mutex
	reqs []RequestInfo
}

func (l *listenerRecorder) Request(i RequestInfo) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reqs = append(l.reqs, i)
}

func TestRequestsCarryTheirListener(t *testing.T) {
	rec := &listenerRecorder{}
	gen := newGenWith(t, &Generation{Engine: &engine.Fake{}, Log: quiet, Events: rec})
	ctl := newServer(t, (&Control{Engine: &engine.Fake{}, Model: Model{ID: "m"}, Log: quiet, Events: rec}).Handler())

	getJSON(t, ctl.URL+"/info")
	if resp, err := http.Get(gen.URL + "/status"); err == nil { // the wrong port: 404
		resp.Body.Close()
	}
	req, _ := http.NewRequest("OPTIONS", gen.URL+"/generate", nil)
	if resp, err := http.DefaultClient.Do(req); err == nil {
		resp.Body.Close()
	}

	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.reqs) != 3 {
		t.Fatalf("requests %+v", rec.reqs)
	}
	if r := rec.reqs[0]; r.Listener != "control" || r.Path != "/info" {
		t.Errorf("control request %+v", r)
	}
	if r := rec.reqs[1]; r.Listener != "generation" || r.Path != "/status" || r.Status != 404 {
		t.Errorf("/status on the generation port must count as the generation port: %+v", r)
	}
	if r := rec.reqs[2]; r.Listener != "generation" || r.Method != "OPTIONS" {
		t.Errorf("preflight %+v", r)
	}
}

// slowProgress delays every progress event, like a client that reads slowly.
type slowProgress struct {
	NoEvents
	mu     sync.Mutex
	timing Timing
}

func (s *slowProgress) GenerateProgress(int, int) { time.Sleep(100 * time.Millisecond) }
func (s *slowProgress) GenerateDone(t Timing, _ error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.timing = t
}

func TestSlowProgressDeliveryIsNotEngineTime(t *testing.T) {
	ev := &slowProgress{}
	srv := newGenWith(t, &Generation{Engine: &engine.Fake{StepDelay: time.Millisecond}, Log: quiet, Events: ev})
	readEvents(t, post(t, srv.URL+"/generate", `{"prompt":"x","steps":3,"width":64,"height":64}`).Body)
	ev.mu.Lock()
	defer ev.mu.Unlock()
	if ev.timing.Progress < 300*time.Millisecond || ev.timing.Engine > 200*time.Millisecond {
		t.Fatalf("timing %+v: slow progress delivery counted as engine time", ev.timing)
	}
}

func TestKeepGetsEveryFinishedImage(t *testing.T) {
	type kept struct {
		id      string
		w, h    int
		pngData bool
		seed    uint32
	}
	got := make(chan kept, 2)
	g := &Generation{Engine: &engine.Fake{}, Log: quiet,
		Keep: func(id string, img image.Image, pngData []byte, seed uint32) {
			got <- kept{id, img.Bounds().Dx(), img.Bounds().Dy(), pngData != nil, seed}
		}}
	srv := newGenWith(t, g)
	readEvents(t, post(t, srv.URL+"/generate", `{"prompt":"fox","steps":1,"width":64,"height":64,"seed":7,"output_format":"png"}`).Body)
	readEvents(t, post(t, srv.URL+"/generate", `{"prompt":"fox","steps":1,"width":64,"height":64,"seed":8}`).Body)
	// Each Keep runs in its own goroutine, so match them by seed.
	want := map[uint32]kept{7: {"", 64, 64, true, 7}, 8: {"", 64, 64, false, 8}}
	for range want {
		select {
		case k := <-got:
			if !strings.HasPrefix(k.id, "r") {
				t.Errorf("no request id: %+v", k)
			}
			k.id = "" // ids count up across the package's tests
			if k != want[k.seed] {
				t.Errorf("kept %+v, want %+v", k, want[k.seed])
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Keep was not called")
		}
	}
}

func TestKeepSkipsCopiesWhenSavesFallBehind(t *testing.T) {
	block := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	var logs strings.Builder
	var logMu sync.Mutex
	g := &Generation{Engine: &engine.Fake{}, Log: slog.New(slog.NewTextHandler(lockedWriter{&logMu, &logs}, nil)),
		Keep: func(string, image.Image, []byte, uint32) {
			mu.Lock()
			calls++
			mu.Unlock()
			<-block // a stalled disk
		}}
	srv := newGenWith(t, g)
	for i := 0; i < maxPendingKeeps+2; i++ {
		readEvents(t, post(t, srv.URL+"/generate", `{"prompt":"fox","steps":1,"width":64,"height":64}`).Body)
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	n := calls
	mu.Unlock()
	close(block)
	if n != maxPendingKeeps {
		t.Fatalf("%d saves running, want at most %d", n, maxPendingKeeps)
	}
	logMu.Lock()
	defer logMu.Unlock()
	if strings.Count(logs.String(), "image copy skipped") != 2 {
		t.Fatalf("logs:\n%s", logs.String())
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	w  *strings.Builder
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func TestWaitKeptWaitsForRunningCopies(t *testing.T) {
	release := make(chan struct{})
	var done atomic.Bool
	g := &Generation{Engine: &engine.Fake{}, Log: quiet,
		Keep: func(string, image.Image, []byte, uint32) {
			<-release
			done.Store(true)
		}}
	srv := newGenWith(t, g)
	readEvents(t, post(t, srv.URL+"/generate", `{"prompt":"fox","steps":1,"width":64,"height":64}`).Body)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := g.WaitKept(ctx); err == nil {
		t.Fatal("WaitKept returned while a copy was still being saved")
	}
	close(release)
	if err := g.WaitKept(context.Background()); err != nil || !done.Load() {
		t.Fatalf("WaitKept: %v, done %v", err, done.Load())
	}
}

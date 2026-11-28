package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/olecve/dreambridge/internal/engine"
)

func newControl(t *testing.T, e engine.Engine) *httptest.Server {
	c := &Control{
		Engine:  e,
		Model:   Model{ID: "fake", Name: "Fake", GenerationSize: 512, Steps: 20, CFG: 7, Scheduler: "dpm"},
		Device:  "test",
		Version: "test",
		Log:     quiet,
	}
	srv := httptest.NewServer(c.Handler())
	t.Cleanup(srv.Close)
	return srv
}

func getJSON(t *testing.T, url string) map[string]any {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestControlInfoAndModels(t *testing.T) {
	srv := newControl(t, &engine.Fake{})
	info := getJSON(t, srv.URL+"/info")
	if info["app"] != "localdream" || info["protocol"] != float64(1) {
		t.Fatalf("info = %+v", info)
	}
	cat := getJSON(t, srv.URL+"/models")
	models := cat["models"].([]any)
	m := models[0].(map[string]any)
	if len(models) != 1 || m["id"] != "fake" || m["defaults"].(map[string]any)["scheduler"] != "dpm" {
		t.Fatalf("models = %+v", cat)
	}
	if _, ok := cat["upscalers"].([]any); !ok {
		t.Fatalf("upscalers must be an array: %+v", cat["upscalers"])
	}
}

func TestControlSelectStatusStop(t *testing.T) {
	srv := newControl(t, &engine.Fake{})
	if st := getJSON(t, srv.URL+"/status"); st["state"] != "idle" || st["serving_model_id"] != nil {
		t.Fatalf("initial status = %+v", st)
	}

	if resp := post(t, srv.URL+"/select", `{"model_id":"nope"}`); resp.StatusCode != 404 {
		t.Fatalf("unknown model status = %d", resp.StatusCode)
	}
	if resp := post(t, srv.URL+"/select", `{"model_id":"fake","width":768,"height":512}`); resp.StatusCode != 200 {
		t.Fatalf("select status = %d", resp.StatusCode)
	}
	st := getJSON(t, srv.URL+"/status")
	if st["state"] != "running" || st["serving_model_id"] != "fake" || st["width"] != float64(768) || st["height"] != float64(512) {
		t.Fatalf("status after select = %+v", st)
	}

	var stale map[string]any
	json.NewDecoder(post(t, srv.URL+"/stop", `{"model_id":"older"}`).Body).Decode(&stale)
	if stale["ignored"] != true {
		t.Fatalf("stale stop = %+v", stale)
	}
	post(t, srv.URL+"/stop", `{"model_id":"fake"}`)
	if st := getJSON(t, srv.URL+"/status"); st["state"] != "idle" {
		t.Fatalf("status after stop = %+v", st)
	}
}

func TestControlSelectReportsEngineError(t *testing.T) {
	srv := newControl(t, failingEngine{&engine.Fake{}})
	post(t, srv.URL+"/select", `{"model_id":"fake"}`)
	st := getJSON(t, srv.URL+"/status")
	if st["state"] != "error" || st["error_model_id"] != "fake" || st["message"] == nil {
		t.Fatalf("status = %+v", st)
	}
}

func TestControlSetModelResetsStatus(t *testing.T) {
	c := &Control{Engine: &engine.Fake{}, Model: Model{ID: "old"}, Log: quiet}
	srv := newServer(t, c.Handler())
	post(t, srv.URL+"/select", `{"model_id":"old"}`)
	c.SetModel(Model{ID: "new", Name: "New"}, nil)
	if st := getJSON(t, srv.URL+"/status"); st["state"] != "idle" {
		t.Fatalf("status after SetModel = %+v", st)
	}
	cat := getJSON(t, srv.URL+"/models")
	if id := cat["models"].([]any)[0].(map[string]any)["id"]; id != "new" {
		t.Fatalf("catalog id = %v", id)
	}
	if resp := post(t, srv.URL+"/select", `{"model_id":"old"}`); resp.StatusCode != 404 {
		t.Fatalf("old model still selectable: %d", resp.StatusCode)
	}
}

// switchableHealth is an engine whose health the test sets.
type switchableHealth struct {
	engine.Fake
	mu  sync.Mutex
	err error
}

func (e *switchableHealth) Health(context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.err
}

func (e *switchableHealth) set(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.err = err
}

func TestControlStatusFollowsEngineAfterSelect(t *testing.T) {
	eng := &switchableHealth{err: engine.NotReady("sd-server has no models loaded")}
	srv := newControl(t, eng)

	// Selected while the model loads: starting, not error. The Local Dream app
	// gives up at once on error.
	post(t, srv.URL+"/select", `{"model_id":"fake","width":512,"height":512}`)
	if st := getJSON(t, srv.URL+"/status"); st["state"] != "starting" || st["error_model_id"] != nil {
		t.Fatalf("while loading: %+v", st)
	}

	eng.set(nil)
	if st := getJSON(t, srv.URL+"/status"); st["state"] != "running" || st["message"] != nil {
		t.Fatalf("after loading: %+v", st)
	}

	eng.set(errors.New("sd-server exited: signal: killed"))
	st := getJSON(t, srv.URL+"/status")
	if st["state"] != "error" || st["error_model_id"] != "fake" || st["message"] != "sd-server exited: signal: killed" {
		t.Fatalf("after a crash: %+v", st)
	}
}

func TestControlUpscalerNeedsAnUpscalingEngine(t *testing.T) {
	srv := newControl(t, &engine.SDServer{BaseURL: "http://127.0.0.1:1"})
	post(t, srv.URL+"/select", `{"model_id":"__upscaler__"}`)
	// sd-server is unreachable here, so the engine is not ready yet: starting.
	if st := getJSON(t, srv.URL+"/status"); st["state"] != "starting" {
		t.Fatalf("status = %+v", st)
	}

	srv = newControl(t, &noUpscale{})
	post(t, srv.URL+"/select", `{"model_id":"__upscaler__"}`)
	if st := getJSON(t, srv.URL+"/status"); st["state"] != "error" || !strings.Contains(st["message"].(string), "upscaling is not supported") {
		t.Fatalf("status = %+v", st)
	}

	srv = newControl(t, &engine.Fake{})
	post(t, srv.URL+"/select", `{"model_id":"__upscaler__"}`)
	if st := getJSON(t, srv.URL+"/status"); st["state"] != "running" {
		t.Fatalf("fake engine upscales: %+v", st)
	}
}

// noUpscale is healthy but cannot upscale, like sd-server.
type noUpscale struct{ engine.Fake }

func (*noUpscale) CanUpscale() bool { return false }

// slowHealth blocks Health until released, so a test can switch models
// while /status waits for it.
type slowHealth struct {
	engine.Fake
	entered chan struct{}
	release chan struct{}
}

func (e *slowHealth) Health(context.Context) error {
	select {
	case e.entered <- struct{}{}:
	default:
	}
	<-e.release
	return nil
}

func TestStatusDoesNotPairOldSelectionWithNewModel(t *testing.T) {
	eng := &slowHealth{entered: make(chan struct{}, 1), release: make(chan struct{})}
	c := &Control{Engine: eng, Model: Model{ID: "old"}, Log: quiet}
	srv := newServer(t, c.Handler())

	// Select the old model (its health check is released at once).
	go func() { <-eng.entered; eng.release <- struct{}{} }()
	post(t, srv.URL+"/select", `{"model_id":"old","width":512,"height":512}`)

	got := make(chan map[string]any, 1)
	go func() { got <- getJSON(t, srv.URL+"/status") }()
	<-eng.entered // /status is checking the engine
	c.SetModel(Model{ID: "new"}, nil)
	close(eng.release)

	if st := <-got; st["serving_model_id"] != nil || st["state"] != "idle" {
		t.Fatalf("status after a switch during the check = %+v, want idle with no selection", st)
	}
}

// waitStatus polls /status until it reports state, or fails.
func waitStatus(t *testing.T, url, state string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := getJSON(t, url+"/status")
		if st["state"] == state {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("status never became %q: %+v", state, st)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestControlSwitchesToAnotherModel(t *testing.T) {
	release := make(chan struct{})
	c := &Control{Engine: &engine.Fake{}, Model: Model{ID: "a"}, Log: quiet,
		Others: func() []Model { return []Model{{ID: "a"}, {ID: "b", Name: "B", Steps: 30}} },
	}
	c.SwitchTo = func(id string) error {
		<-release // sd-server starting
		c.SetModel(Model{ID: id, Name: "B"}, nil)
		return nil
	}
	srv := newServer(t, c.Handler())

	models := getJSON(t, srv.URL+"/models")["models"].([]any)
	if len(models) != 2 || models[0].(map[string]any)["id"] != "a" || models[1].(map[string]any)["id"] != "b" {
		t.Fatalf("catalog should list the model in use first, then the others once: %+v", models)
	}
	if resp := post(t, srv.URL+"/select", `{"model_id":"b","width":512,"height":768}`); resp.StatusCode != 200 {
		t.Fatalf("select b: %d", resp.StatusCode)
	}
	st := getJSON(t, srv.URL+"/status")
	if st["state"] != "starting" || st["serving_model_id"] != "b" || st["height"] != float64(768) {
		t.Fatalf("while switching: %+v", st)
	}
	close(release)
	st = waitStatus(t, srv.URL, "running")
	if st["serving_model_id"] != "b" || st["width"] != float64(512) {
		t.Fatalf("after the switch: %+v", st)
	}
	if resp := post(t, srv.URL+"/select", `{"model_id":"nope"}`); resp.StatusCode != 404 {
		t.Fatalf("unknown model: %d", resp.StatusCode)
	}
}

func TestControlReportsAFailedSwitch(t *testing.T) {
	c := &Control{Engine: &engine.Fake{}, Model: Model{ID: "a"}, Log: quiet,
		Others:   func() []Model { return []Model{{ID: "b"}} },
		SwitchTo: func(string) error { return errors.New("sd-server not found") },
	}
	srv := newServer(t, c.Handler())
	post(t, srv.URL+"/select", `{"model_id":"b"}`)
	st := waitStatus(t, srv.URL, "error")
	if st["error_model_id"] != "b" || st["message"] != "sd-server not found" {
		t.Fatalf("failed switch: %+v", st)
	}
	// Selecting the model in use again clears the error.
	post(t, srv.URL+"/select", `{"model_id":"a"}`)
	if st := getJSON(t, srv.URL+"/status"); st["state"] != "running" || st["serving_model_id"] != "a" {
		t.Fatalf("after selecting a: %+v", st)
	}
}

func TestControlWithoutSwitchingListsOnlyTheModelInUse(t *testing.T) {
	c := &Control{Engine: &engine.Fake{}, Model: Model{ID: "a"}, Log: quiet,
		Others: func() []Model { return []Model{{ID: "b"}} }, // no SwitchTo
	}
	srv := newServer(t, c.Handler())
	if models := getJSON(t, srv.URL+"/models")["models"].([]any); len(models) != 1 {
		t.Fatalf("models = %+v", models)
	}
	if resp := post(t, srv.URL+"/select", `{"model_id":"b"}`); resp.StatusCode != 404 {
		t.Fatalf("select b without SwitchTo: %d", resp.StatusCode)
	}
}

func TestControlKeepsTheNewestOfOverlappingSwitches(t *testing.T) {
	gates := map[string]chan struct{}{"b": make(chan struct{}), "c": make(chan struct{}), "a": make(chan struct{})}
	c := &Control{Engine: &engine.Fake{}, Model: Model{ID: "a"}, Log: quiet,
		Others: func() []Model { return []Model{{ID: "a"}, {ID: "b"}, {ID: "c"}} },
	}
	c.SwitchTo = func(id string) error {
		<-gates[id]
		c.SetModel(Model{ID: id}, nil)
		return nil
	}
	srv := newServer(t, c.Handler())

	// B, then C while B is starting: B finishing must not clear C.
	post(t, srv.URL+"/select", `{"model_id":"b"}`)
	post(t, srv.URL+"/select", `{"model_id":"c"}`)
	close(gates["b"])
	time.Sleep(50 * time.Millisecond)
	if st := getJSON(t, srv.URL+"/status"); st["serving_model_id"] != "c" || st["state"] != "starting" {
		t.Fatalf("after B finished: %+v", st)
	}
	close(gates["c"])
	if st := waitStatus(t, srv.URL, "running"); st["serving_model_id"] != "c" {
		t.Fatalf("after C finished: %+v", st)
	}

	// Back to the model in use while another is starting switches back.
	gates["b"], gates["c"] = make(chan struct{}), make(chan struct{})
	post(t, srv.URL+"/select", `{"model_id":"b"}`)
	post(t, srv.URL+"/select", `{"model_id":"c"}`) // c is in use now
	close(gates["b"])
	time.Sleep(50 * time.Millisecond)
	if st := getJSON(t, srv.URL+"/status"); st["serving_model_id"] != "c" || st["state"] != "starting" {
		t.Fatalf("selecting the model in use during a switch: %+v", st)
	}
	close(gates["c"])
	if st := waitStatus(t, srv.URL, "running"); st["serving_model_id"] != "c" {
		t.Fatalf("after switching back: %+v", st)
	}
}

func TestControlSwitchesBackToAModelOutsideOthers(t *testing.T) {
	gate := make(chan struct{})
	var started []string
	var mu sync.Mutex
	c := &Control{Engine: &engine.Fake{}, Model: Model{ID: "elsewhere"}, Log: quiet,
		Others: func() []Model { return []Model{{ID: "b"}} }, // the model in use is not in the folder
	}
	c.SwitchTo = func(id string) error {
		if id == "b" {
			<-gate
		}
		mu.Lock()
		started = append(started, id)
		mu.Unlock()
		c.SetModel(Model{ID: id}, nil)
		return nil
	}
	srv := newServer(t, c.Handler())
	post(t, srv.URL+"/select", `{"model_id":"b"}`)
	if resp := post(t, srv.URL+"/select", `{"model_id":"elsewhere"}`); resp.StatusCode != 200 {
		t.Fatalf("selecting the model in use during a switch: %d", resp.StatusCode)
	}
	close(gate)
	if st := waitStatus(t, srv.URL, "running"); st["serving_model_id"] != "elsewhere" {
		t.Fatalf("status %+v", st)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(started) == 0 || started[len(started)-1] != "elsewhere" { // b may be skipped
		t.Fatalf("started %v", started)
	}
}

func TestControlOlderSwitchToTheSameModelDoesNotDecideTheNewest(t *testing.T) {
	first := make(chan struct{})
	var calls int
	var mu sync.Mutex
	c := &Control{Engine: &engine.Fake{}, Model: Model{ID: "a"}, Log: quiet,
		Others: func() []Model { return []Model{{ID: "b"}, {ID: "c"}} },
	}
	c.SwitchTo = func(id string) error {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 { // the first B fails after the newer selections came in
			<-first
			return errors.New("transient failure")
		}
		c.SetModel(Model{ID: id}, nil)
		return nil
	}
	srv := newServer(t, c.Handler())
	post(t, srv.URL+"/select", `{"model_id":"b"}`)
	time.Sleep(20 * time.Millisecond) // the first B is running
	post(t, srv.URL+"/select", `{"model_id":"c"}`)
	post(t, srv.URL+"/select", `{"model_id":"b"}`)
	close(first)
	st := waitStatus(t, srv.URL, "running")
	if st["serving_model_id"] != "b" {
		t.Fatalf("the newest B should run, not report the first B's error: %+v", st)
	}
}

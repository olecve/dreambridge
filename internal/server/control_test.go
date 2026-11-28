package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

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
	c.SetModel(Model{ID: "new", Name: "New"})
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

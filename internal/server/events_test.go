package server

import (
	"fmt"
	"strings"
	"sync"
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

func (r *recorder) Request(ip, method, path string, status int, _ time.Duration) {
	r.add("request %s %s %s %d", ip, method, path, status)
}
func (r *recorder) ModelSelected(id string, w, h int, err error) {
	r.add("select %s %dx%d %v", id, w, h, err)
}
func (r *recorder) GenerateStart(p string, w, h, steps int) {
	r.add("start %q %dx%d %d", p, w, h, steps)
}
func (r *recorder) GenerateProgress(step, total int) { r.add("progress %d/%d", step, total) }
func (r *recorder) GenerateDone(_ time.Duration, _ int64, err error) {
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

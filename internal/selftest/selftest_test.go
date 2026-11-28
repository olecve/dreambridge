package selftest

import (
	"context"
	"image"
	"image/color"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/olecve/dreambridge/internal/engine"
	"github.com/olecve/dreambridge/internal/server"
)

func TestRunAgainstRealServerWithFakeEngine(t *testing.T) {
	gen := &server.Generation{Engine: &engine.Fake{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	srv := httptest.NewServer(gen.Handler())
	defer srv.Close()

	var steps []int
	res, err := Run(context.Background(), Options{
		BaseURL: srv.URL, OutDir: t.TempDir(), Steps: 3, CFG: 7, Width: 128, Height: 96,
		Progress: func(step, total int) { steps = append(steps, step) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 3 || res.Width != 128 || res.Height != 96 || res.Warning != "" {
		t.Fatalf("steps %v, result %+v", steps, res)
	}
	f, err := os.Open(res.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil || cfg.Width != 128 || !strings.Contains(res.Path, "seed42") {
		t.Fatalf("saved file %s: %+v %v", res.Path, cfg, err)
	}
}

func TestRunReportsErrors(t *testing.T) {
	// A 400 before the stream starts.
	gen := &server.Generation{Engine: &engine.Fake{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	srv := httptest.NewServer(gen.Handler())
	defer srv.Close()
	_, err := Run(context.Background(), Options{BaseURL: srv.URL, OutDir: t.TempDir(), Steps: 1, Width: 100, Height: 64})
	if err == nil || !strings.Contains(err.Error(), "HTTP 400") || !strings.Contains(err.Error(), "multiples of 8") {
		t.Fatalf("err = %v", err)
	}

	// An error event in the stream.
	stream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"message\":\"sd-server error: out of memory\"}\n\n")
	}))
	defer stream.Close()
	_, err = Run(context.Background(), Options{BaseURL: stream.URL, OutDir: t.TempDir(), Steps: 1, Width: 64, Height: 64})
	if err == nil || !strings.Contains(err.Error(), "out of memory") {
		t.Fatalf("err = %v", err)
	}

	// Nothing listening.
	if _, err := Run(context.Background(), Options{BaseURL: "http://127.0.0.1:1", OutDir: t.TempDir()}); err == nil {
		t.Fatal("expected a connection error")
	}
}

func TestCheckFlagsSolidColor(t *testing.T) {
	solid := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	if check(solid) == "" {
		t.Fatal("solid black image not flagged")
	}
	solid.Set(40, 40, color.White)
	solid.Set(32, 32, color.White)
	if w := check(solid); w != "" {
		t.Fatalf("image with detail flagged: %s", w)
	}
}

package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// dglMock is an sd-server that runs upscale jobs: it reads the image file
// the script names and answers with an image four times as large.
type dglMock struct {
	mu        sync.Mutex
	polls     int
	source    string
	fail      string // a job error message, or ""
	scale     int    // the upscaler's scale; 0 means 4
	hang      bool   // the job never ends
	cancelled bool
}

var loadRe = regexp.MustCompile(`image::load\(("(?:[^"\\]|\\.)*")\)`)

func (d *dglMock) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /sdcpp/v1/dgl/jobs", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Source string }
		json.NewDecoder(r.Body).Decode(&body)
		d.mu.Lock()
		d.source = body.Source
		d.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(map[string]any{"id": "job_1", "poll_url": "/sdcpp/v1/jobs/job_1", "status": "queued"})
	})
	mux.HandleFunc("GET /sdcpp/v1/jobs/job_1", func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		d.polls++
		polls, source, fail, hang := d.polls, d.source, d.fail, d.hang
		d.mu.Unlock()
		switch {
		case hang || polls < 2:
			json.NewEncoder(w).Encode(map[string]any{"id": "job_1", "status": "running"})
		case fail != "":
			json.NewEncoder(w).Encode(map[string]any{"id": "job_1", "status": "failed", "error": map[string]string{"code": "execution", "message": fail}})
		default:
			m := loadRe.FindStringSubmatch(source)
			var path string
			if m == nil || json.Unmarshal([]byte(m[1]), &path) != nil {
				t.Errorf("no image path in the script:\n%s", source)
				return
			}
			f, err := os.Open(path)
			if err != nil {
				t.Errorf("the image file: %v", err)
				return
			}
			in, err := png.Decode(f)
			f.Close()
			if err != nil {
				t.Errorf("the image file is not a PNG: %v", err)
				return
			}
			b := in.Bounds()
			scale := d.scale
			if scale == 0 {
				scale = 4
			}
			var buf bytes.Buffer
			png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, b.Dx()*scale, b.Dy()*scale)))
			json.NewEncoder(w).Encode(map[string]any{"id": "job_1", "status": "completed", "result": map[string]any{
				"type": "dict", "media": []map[string]string{{"name": "result", "mime_type": "image/png", "b64_json": base64.StdEncoding.EncodeToString(buf.Bytes())}},
			}})
		}
	})
	mux.HandleFunc("POST /sdcpp/v1/jobs/job_1/cancel", func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		d.cancelled = true
		d.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"id": "job_1", "status": "cancelled"})
	})
	return mux
}

func upscaleEngine(t *testing.T, d *dglMock, allowed string) *SDServer {
	srv := httptest.NewServer(d.handler(t))
	t.Cleanup(srv.Close)
	return &SDServer{BaseURL: srv.URL, PollInterval: time.Millisecond,
		UpscalerFile: func(p string) (string, bool) { return p, p == allowed }}
}

func TestSDServerUpscalesThroughADGLJob(t *testing.T) {
	d := &dglMock{}
	// A Windows path: its backslashes must reach DGL as one character each.
	up := `C:\models\upscalers\RealESRGAN "x4".pth`
	s := upscaleEngine(t, d, up)
	if !CanUpscale(s) {
		t.Fatal("upscaling should be on")
	}
	out, err := s.Upscale(context.Background(), image.NewNRGBA(image.Rect(0, 0, 5, 3)), up)
	if err != nil {
		t.Fatal(err)
	}
	if b := out.Bounds(); b.Dx() != 20 || b.Dy() != 12 {
		t.Fatalf("result %v", b)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	quoted, _ := json.Marshal(up)
	if !strings.Contains(d.source, "load_upscaler("+string(quoted)+`, backend = "")`) || !strings.Contains(d.source, "upscale(upscaler, image)") {
		t.Fatalf("script:\n%s", d.source)
	}
}

func TestSDServerUpscaleChecksTheUpscaler(t *testing.T) {
	d := &dglMock{}
	s := upscaleEngine(t, d, "/models/upscalers/a.pth")
	if _, err := s.Upscale(context.Background(), image.NewNRGBA(image.Rect(0, 0, 2, 2)), "/etc/passwd"); err == nil || !strings.Contains(err.Error(), "unknown upscaler") {
		t.Fatalf("err = %v", err)
	}
	if d.source != "" {
		t.Fatal("a job was sent for an unknown upscaler")
	}
	if _, err := (&SDServer{}).Upscale(context.Background(), image.NewNRGBA(image.Rect(0, 0, 2, 2)), "x"); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("without upscalers: %v", err)
	}
	if CanUpscale(&SDServer{}) {
		t.Fatal("upscaling should be off without UpscalerFile")
	}
}

func TestSDServerUpscaleReportsAFailedJob(t *testing.T) {
	d := &dglMock{fail: "out_of_memory: need 3 GB"}
	s := upscaleEngine(t, d, "a.pth")
	_, err := s.Upscale(context.Background(), image.NewNRGBA(image.Rect(0, 0, 2, 2)), "a.pth")
	if err == nil || !strings.Contains(err.Error(), "out_of_memory: need 3 GB") {
		t.Fatalf("err = %v", err)
	}
}

func TestSDServerUpscaleCancelsTheJobWhenTheClientLeaves(t *testing.T) {
	d := &dglMock{hang: true}
	s := upscaleEngine(t, d, "a.pth")
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := s.Upscale(ctx, image.NewNRGBA(image.Rect(0, 0, 2, 2)), "a.pth"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.cancelled {
		t.Fatal("the job was not cancelled")
	}
}

func TestSDServerUpscalerUsesTheModesBackend(t *testing.T) {
	d := &dglMock{}
	s := upscaleEngine(t, d, "a.pth")
	s.UpscalerBackend = "cpu"
	if _, err := s.Upscale(context.Background(), image.NewNRGBA(image.Rect(0, 0, 2, 2)), "a.pth"); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !strings.Contains(d.source, `load_upscaler("a.pth", backend = "cpu")`) {
		t.Fatalf("script:\n%s", d.source)
	}
}

func TestSDServerUpscaleResolvesTheClientsToken(t *testing.T) {
	d := &dglMock{}
	srv := httptest.NewServer(d.handler(t))
	t.Cleanup(srv.Close)
	file := "/Users/Jürgen/models/upscalers/x4.pth"
	s := &SDServer{BaseURL: srv.URL, PollInterval: time.Millisecond,
		UpscalerFile: func(p string) (string, bool) { return file, p == "upscalers/x4" }}
	if _, err := s.Upscale(context.Background(), image.NewNRGBA(image.Rect(0, 0, 2, 2)), "upscalers/x4"); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	quoted, _ := json.Marshal(file)
	if !strings.Contains(d.source, "load_upscaler("+string(quoted)) {
		t.Fatalf("script:\n%s", d.source)
	}
}

func TestSDServerUpscaleRejectsAnUpscalerThatIsNot4x(t *testing.T) {
	d := &dglMock{scale: 2}
	s := upscaleEngine(t, d, "2x-mosr.pth")
	_, err := s.Upscale(context.Background(), image.NewNRGBA(image.Rect(0, 0, 5, 3)), "2x-mosr.pth")
	if err == nil || !strings.Contains(err.Error(), "not 4x") {
		t.Fatalf("err = %v", err)
	}
}

func TestSDServerUpscaleRejectsImagesOverSDServersLimit(t *testing.T) {
	d := &dglMock{}
	s := upscaleEngine(t, d, "a.pth")
	_, err := s.Upscale(context.Background(), image.NewNRGBA(image.Rect(0, 0, 4096, 1025)), "a.pth")
	if err == nil || !strings.Contains(err.Error(), "too large to upscale") {
		t.Fatalf("err = %v", err)
	}
	if d.source != "" {
		t.Fatal("a job was sent for an image sd-server would refuse")
	}
	if _, err := s.Upscale(context.Background(), image.NewNRGBA(image.Rect(0, 0, 64, 64)), "a.pth"); err != nil {
		t.Fatalf("a small image: %v", err)
	}
}

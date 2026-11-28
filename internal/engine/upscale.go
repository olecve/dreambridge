package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// ErrUpscaleRequest marks an upscale refused before sd-server saw it, such
// as an unknown upscaler or a too large image: sd-server's output has no
// part in it.
var ErrUpscaleRequest = errors.New("upscale request refused")

// MaxUpscalePixels is the largest image sd-server upscales 4x: its upscale
// makes at most 64 Mi pixels (and 16384 per side, which /upscale's 4096
// side limit keeps).
const MaxUpscalePixels = 64 * 1024 * 1024 / 16

// CanUpscale reports whether upscaling is on (see UpscalerFile).
func (s *SDServer) CanUpscale() bool { return s.UpscalerFile != nil }

// Upscale runs an ESRGAN model on img. sd-server has no upscale endpoint
// of its own, but its DGL job API can load an upscaler and run it on an
// image file, so the image goes through a temporary PNG.
func (s *SDServer) Upscale(ctx context.Context, img image.Image, upscalerPath string) (image.Image, error) {
	if s.UpscalerFile == nil {
		return nil, ErrNotSupported
	}
	file, ok := s.UpscalerFile(upscalerPath)
	if !ok {
		return nil, fmt.Errorf("%w: unknown upscaler %q", ErrUpscaleRequest, upscalerPath)
	}
	if b := img.Bounds(); int64(b.Dx())*int64(b.Dy()) > MaxUpscalePixels {
		return nil, fmt.Errorf("%w: image too large to upscale: %dx%d; sd-server makes at most 64 megapixels, so at 4x the image may have at most %d pixels (for example 2048x2048)", ErrUpscaleRequest, b.Dx(), b.Dy(), MaxUpscalePixels)
	}
	in, err := os.CreateTemp("", "dreambridge-upscale-*.png")
	if err != nil {
		return nil, err
	}
	defer os.Remove(in.Name())
	err = png.Encode(in, img)
	if cerr := in.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, fmt.Errorf("write the image for sd-server: %w", err)
	}

	job, err := s.startDGLJob(ctx, upscaleScript(file, in.Name(), s.UpscalerBackend))
	if err != nil {
		return nil, err
	}
	res, err := s.waitDGLJob(ctx, job)
	if err != nil {
		return nil, err
	}
	for _, m := range res.Media {
		if m.MimeType == "image/png" && m.B64JSON != "" {
			data, err := base64.StdEncoding.DecodeString(m.B64JSON)
			if err != nil {
				return nil, fmt.Errorf("sd-server upscale result: %w", err)
			}
			out, err := png.Decode(bytes.NewReader(data))
			if err != nil {
				return nil, fmt.Errorf("sd-server upscale result: %w", err)
			}
			// /upscale promises 4x, like Local Dream; a 2x MoSR model would
			// otherwise send back a smaller image without a word.
			ib, ob := img.Bounds(), out.Bounds()
			if ob.Dx() != 4*ib.Dx() || ob.Dy() != 4*ib.Dy() {
				return nil, fmt.Errorf("this upscaler is not 4x: it made %dx%d from %dx%d; use a 4x upscaler", ob.Dx(), ob.Dy(), ib.Dx(), ib.Dy())
			}
			return out, nil
		}
	}
	return nil, errors.New("sd-server upscale job returned no image")
}

// upscaleScript is the DGL program: load the upscaler on backend ("" for
// sd-server's default) and the image, upscale, and return the result as
// PNG. DGL takes JSON string literals,
// so json.Marshal quotes the paths safely, backslashes included.
func upscaleScript(upscalerPath, imagePath, backend string) string {
	q := func(s string) string {
		b, _ := json.Marshal(s)
		return string(b)
	}
	return fmt.Sprintf(`# version: 0.0.0
fn main() {
    upscaler = load_upscaler(%s, backend = %s)
    image = image::load(%s)
    return image::encode(upscale(upscaler, image), format = "png")
}
`, q(upscalerPath), q(backend), q(imagePath))
}

// dglJob is the part of sd-server's job answer that is used.
type dglJob struct {
	ID      string `json:"id"`
	PollURL string `json:"poll_url"`
	Status  string `json:"status"`
	Error   *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Result *dglResult `json:"result"`
}

// dglResult holds a job's encoded media, such as the PNG image::encode
// returned.
type dglResult struct {
	Media []struct {
		MimeType string `json:"mime_type"`
		B64JSON  string `json:"b64_json"`
	} `json:"media"`
}

func (s *SDServer) startDGLJob(ctx context.Context, source string) (dglJob, error) {
	payload, _ := json.Marshal(map[string]string{"source": source})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url("/sdcpp/v1/dgl/jobs"), bytes.NewReader(payload))
	if err != nil {
		return dglJob{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	var job dglJob
	if err := s.doJSON(req, &job); err != nil {
		return dglJob{}, fmt.Errorf("sd-server upscale job: %w", err)
	}
	if job.PollURL == "" {
		return dglJob{}, errors.New("sd-server upscale job: no poll_url in the answer")
	}
	return job, nil
}

// waitDGLJob polls the job until it ends. If ctx ends first (the client
// hung up), the job is cancelled so sd-server does not keep working.
func (s *SDServer) waitDGLJob(ctx context.Context, job dglJob) (*dglResult, error) {
	interval := s.PollInterval
	if interval <= 0 {
		interval = 200 * time.Millisecond
	}
	for {
		switch job.Status {
		case "completed":
			if job.Result == nil {
				return nil, errors.New("sd-server upscale job completed without a result")
			}
			return job.Result, nil
		case "failed", "cancelled":
			msg := job.Status
			if job.Error != nil && job.Error.Message != "" {
				msg = job.Error.Message
			}
			return nil, fmt.Errorf("sd-server upscale failed: %s", msg)
		}
		select {
		case <-ctx.Done():
			s.cancelDGLJob(job.ID)
			return nil, ctx.Err()
		case <-time.After(interval):
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url(job.PollURL), nil)
		if err != nil {
			return nil, err
		}
		var next dglJob
		if err := s.doJSON(req, &next); err != nil {
			if ctx.Err() != nil {
				s.cancelDGLJob(job.ID)
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("sd-server upscale job: %w", err)
		}
		next.PollURL = job.PollURL
		job = next
	}
}

// cancelDGLJob asks sd-server to stop a job, with its own short timeout:
// the request's context has usually ended already.
func (s *SDServer) cancelDGLJob(id string) {
	if id == "" || strings.ContainsAny(id, "/?#") {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url("/sdcpp/v1/jobs/"+id+"/cancel"), nil)
	if err != nil {
		return
	}
	if resp, err := s.client().Do(req); err == nil {
		resp.Body.Close()
	}
}

// doJSON sends req and decodes a JSON answer; a status other than 2xx is
// an error with sd-server's message.
func (s *SDServer) doJSON(req *http.Request, out any) error {
	resp, err := s.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error any `json:"error"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Error != nil {
			return fmt.Errorf("HTTP %d: %v", resp.StatusCode, e.Error)
		}
		return fmt.Errorf("HTTP %d: %.200s", resp.StatusCode, raw)
	}
	return json.Unmarshal(raw, out)
}

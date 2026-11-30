package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/olecve/dreambridge/internal/imageutil"
)

// SDServer forwards requests to a running stable-diffusion.cpp sd-server
// through its Automatic1111-compatible API (/sdapi/v1/txt2img, /img2img and
// /progress). The same code works with the Metal build on macOS and the
// Vulkan build on Windows; only the sd-server binary differs.
type SDServer struct {
	// BaseURL is the sd-server address, for example http://127.0.0.1:1234.
	BaseURL string
	// Client is used for all requests. Generation can take minutes, so it
	// must not have a short overall timeout.
	Client *http.Client
	// PollInterval is how often /sdapi/v1/progress is polled.
	PollInterval time.Duration
	// UpscalerFile, if set, turns upscaling on: it maps a client's
	// X-Upscaler-Path to one of the upscaler files offered, or reports
	// false. sd-server must have been started with --model-dir over them.
	UpscalerFile func(path string) (file string, ok bool)
	// LoRAs, if set, returns the LoRAs to apply to the generation with
	// this request ID, as chosen in the terminal UI; the API has no field
	// for them.
	LoRAs func(id string) []LoRA
	// UpscalerBackend is the backend the upscaler runs on, like "cpu" in CPU
	// only mode or "vulkan1" for the integrated GPU; "" is sd-server's
	// default. DGL jobs choose their own backend, not sd-server's --backend.
	UpscalerBackend string

	// wasReady is set once Health succeeded; after that, losing contact is
	// a failure, not "still starting".
	wasReady atomic.Bool
}

func (s *SDServer) Name() string { return "sd-server" }

func (s *SDServer) client() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return http.DefaultClient
}

func (s *SDServer) url(path string) string {
	return strings.TrimRight(s.BaseURL, "/") + path
}

// Health checks that sd-server answers and has at least one model. Only
// conditions that clear by themselves while sd-server starts count as not
// ready (ErrNotReady); wrong answers and lost contact are failures.
func (s *SDServer) Health(ctx context.Context) error {
	var models []json.RawMessage
	err := s.getJSON(ctx, "/sdapi/v1/sd-models", &models)
	var status *httpStatusError
	var syntax *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	switch {
	case err == nil:
	case errors.As(err, &status) && status.code != http.StatusServiceUnavailable:
		return fmt.Errorf("sd-server at %s answered HTTP %d; is -sd-url pointing at sd-server?", s.BaseURL, status.code)
	case errors.As(err, &syntax), errors.As(err, &typeErr):
		return fmt.Errorf("the server at %s does not answer like sd-server (%v); is -sd-url pointing at sd-server?", s.BaseURL, err)
	case s.wasReady.Load():
		return fmt.Errorf("sd-server at %s stopped answering: %v", s.BaseURL, err)
	default:
		return NotReady("sd-server not reachable at %s (still starting?): %v", s.BaseURL, err)
	}
	if len(models) == 0 {
		return NotReady("sd-server at %s has no models loaded", s.BaseURL)
	}
	s.wasReady.Store(true)
	return nil
}

// httpStatusError is a non-200 answer from sd-server.
type httpStatusError struct{ code int }

func (e *httpStatusError) Error() string { return fmt.Sprintf("HTTP %d", e.code) }

// sdapiRequest is the subset of the A1111 txt2img/img2img body we send.
type sdapiRequest struct {
	Prompt            string   `json:"prompt"`
	NegativePrompt    string   `json:"negative_prompt"`
	Steps             int      `json:"steps"`
	CFGScale          float64  `json:"cfg_scale"`
	Seed              int64    `json:"seed"`
	Width             int      `json:"width"`
	Height            int      `json:"height"`
	SamplerName       string   `json:"sampler_name,omitempty"`
	Scheduler         string   `json:"scheduler,omitempty"`
	IDTask            string   `json:"id_task"`
	InitImages        []string `json:"init_images,omitempty"`
	Mask              string   `json:"mask,omitempty"`
	DenoisingStrength *float64 `json:"denoising_strength,omitempty"`
	LoRA              []LoRA   `json:"lora,omitempty"`
}

// LoRA is one LoRA to apply, in sd-server's structured "lora" field: it
// does not read <lora:...> tags in the prompt. Path is relative to the
// folder sd-server got as --lora-model-dir.
type LoRA struct {
	Path       string  `json:"path"`
	Multiplier float64 `json:"multiplier"`
}

type sdapiResponse struct {
	Images []string `json:"images"`
	Error  string   `json:"error"`
}

type sdapiProgress struct {
	State struct {
		SamplingStep  int `json:"sampling_step"`
		SamplingSteps int `json:"sampling_steps"`
	} `json:"state"`
	CurrentImage *string `json:"current_image"`
}

func (s *SDServer) Generate(ctx context.Context, req Request, progress ProgressFunc) (Result, error) {
	body, endpoint, err := s.buildRequest(req)
	if err != nil {
		return Result{}, err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	type outcome struct {
		img image.Image
		err error
	}
	done := make(chan outcome, 1)
	start := time.Now()
	go func() {
		img, err := s.postGenerate(ctx, endpoint, body)
		done <- outcome{img, err}
	}()

	// Progress is polled in the background with a short timeout, so a slow
	// /progress answer can never delay a finished result.
	polls := make(chan sdapiProgress, 1)
	go s.poll(ctx, body.IDTask, req.WantPreviews, polls)

	var firstStep time.Duration
	lastStep := 0
	for {
		select {
		case out := <-done:
			if ctx.Err() != nil {
				// The request failed because we were cancelled; make sure
				// sd-server stops too.
				s.interrupt()
				return Result{}, ctx.Err()
			}
			if out.err != nil {
				return Result{}, out.err
			}
			if lastStep < req.Steps {
				// The final steps can finish between two polls. Report them so
				// clients always see the progress reach the total.
				if err := progress(req.Steps, req.Steps, nil); err != nil {
					return Result{}, err
				}
			}
			return Result{Image: out.img, Seed: req.Seed, FirstStepMs: firstStep.Milliseconds()}, nil

		case <-ctx.Done():
			s.interrupt()
			return Result{}, ctx.Err()

		case p := <-polls:
			step, total := p.State.SamplingStep, p.State.SamplingSteps
			if total <= 0 || step <= lastStep {
				continue
			}
			if lastStep == 0 {
				firstStep = time.Since(start)
			}
			lastStep = step
			var preview image.Image
			stride := max(req.PreviewStride, 1)
			if req.WantPreviews && p.CurrentImage != nil && *p.CurrentImage != "" && step%stride == 0 {
				preview, _ = imageutil.DecodeBase64(*p.CurrentImage)
			}
			if err := progress(min(step, total), total, preview); err != nil {
				cancel()
				s.interrupt()
				return Result{}, err
			}
		}
	}
}

// pollTimeout bounds one /progress request.
const pollTimeout = 2 * time.Second

// poll reads /sdapi/v1/progress until ctx ends and sends each answer on out,
// replacing an older answer that was not taken yet. Without previews it asks
// sd-server to leave out the preview image.
func (s *SDServer) poll(ctx context.Context, task string, previews bool, out chan sdapiProgress) {
	interval := s.PollInterval
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	path := "/sdapi/v1/progress?id_task=" + url.QueryEscape(task)
	if !previews {
		path += "&skip_current_image=true"
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		var p sdapiProgress
		if err := s.getJSONTimeout(ctx, path, &p, pollTimeout); err != nil {
			continue // polling is best effort; the generation itself decides success
		}
		select {
		case <-out: // drop the unread older answer
		default:
		}
		select {
		case out <- p:
		default:
		}
	}
}

func (s *SDServer) buildRequest(req Request) (sdapiRequest, string, error) {
	sampler, scheduler := MapScheduler(req.Scheduler)
	body := sdapiRequest{
		Prompt:         req.Prompt,
		NegativePrompt: req.NegativePrompt,
		Steps:          req.Steps,
		CFGScale:       req.CFG,
		Seed:           int64(req.Seed),
		Width:          req.Width,
		Height:         req.Height,
		SamplerName:    sampler,
		Scheduler:      scheduler,
		IDTask:         newTaskID(),
	}
	if s.LoRAs != nil {
		body.LoRA = s.LoRAs(req.ID)
	}
	endpoint := "/sdapi/v1/txt2img"
	if req.InitImage != nil {
		endpoint = "/sdapi/v1/img2img"
		initB64, err := imageutil.EncodeBase64(req.InitImage, imageutil.FormatPNG)
		if err != nil {
			return body, "", err
		}
		body.InitImages = []string{initB64}
		strength := req.DenoiseStrength
		body.DenoisingStrength = &strength
		if req.Mask != nil {
			// A1111 and Local Dream agree: white is the area to repaint.
			if body.Mask, err = imageutil.EncodeBase64(req.Mask, imageutil.FormatPNG); err != nil {
				return body, "", err
			}
		}
	}
	return body, endpoint, nil
}

func (s *SDServer) postGenerate(ctx context.Context, endpoint string, body sdapiRequest) (image.Image, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url(endpoint), bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := s.client().Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("sd-server request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read sd-server response: %w", err)
	}
	var out sdapiResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("sd-server returned HTTP %d with invalid JSON: %.200s", resp.StatusCode, raw)
	}
	if resp.StatusCode != http.StatusOK || len(out.Images) == 0 {
		msg := out.Error
		if msg == "" {
			msg = fmt.Sprintf("%.200s", raw)
		}
		return nil, fmt.Errorf("sd-server error (HTTP %d): %s", resp.StatusCode, msg)
	}
	img, err := imageutil.DecodeBase64(out.Images[0])
	if err != nil {
		return nil, fmt.Errorf("sd-server image: %w", err)
	}
	return img, nil
}

// interrupt asks sd-server to stop the running generation. It uses its own
// context because the request context is usually already cancelled.
func (s *SDServer) interrupt() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url("/sdapi/v1/interrupt"), strings.NewReader("{}"))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if resp, err := s.client().Do(req); err == nil {
		resp.Body.Close()
	}
}

func (s *SDServer) getJSON(ctx context.Context, path string, out any) error {
	return s.getJSONTimeout(ctx, path, out, 10*time.Second)
}

func (s *SDServer) getJSONTimeout(ctx context.Context, path string, out any, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url(path), nil)
	if err != nil {
		return err
	}
	resp, err := s.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &httpStatusError{resp.StatusCode}
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// MapScheduler converts an API scheduler name to an sd-server sampler
// and scheduler. An empty scheduler keeps sd-server's default for the model.
func MapScheduler(name string) (sampler, scheduler string) {
	base, karras := strings.CutSuffix(name, "_karras")
	if karras {
		scheduler = "karras"
	}
	switch base {
	case "euler_a", "eulera":
		sampler = "euler_a"
	case "euler":
		sampler = "euler"
	case "lcm":
		sampler = "lcm"
	case "dpm_sde":
		sampler = "dpm++2m_sde"
	default: // "dpm" and anything unknown, like Local Dream's own default
		sampler = "dpm++2m"
	}
	return sampler, scheduler
}

func newTaskID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "ld-" + hex.EncodeToString(b)
}

package server

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/olecve/dreambridge/internal/engine"
	"github.com/olecve/dreambridge/internal/imageutil"
)

// generateBody is the /generate JSON body, with Local Dream's fields. Pointer fields tell
// "missing" apart from a zero value, so defaults match Local Dream's
// RequestParser.hpp.
type generateBody struct {
	Prompt               *string      `json:"prompt"`
	NegativePrompt       string       `json:"negative_prompt"`
	Steps                *int         `json:"steps"`
	CFG                  *float64     `json:"cfg"`
	Scheduler            *string      `json:"scheduler"`
	Seed                 *json.Number `json:"seed"`
	Width                *int         `json:"width"`
	Height               *int         `json:"height"`
	Size                 *int         `json:"size"`
	Image                *string      `json:"image"`
	Mask                 *string      `json:"mask"`
	DenoiseStrength      *float64     `json:"denoise_strength"`
	ShowDiffusionProcess bool         `json:"show_diffusion_process"`
	ShowDiffusionStride  *int         `json:"show_diffusion_stride"`
	PreviewFormat        string       `json:"preview_format"`
	OutputFormat         string       `json:"output_format"`
	// AspectRatio ("16:9") picks the output shape for fixed-canvas models
	// (SDXL). The Local Dream app sends it with every request.
	AspectRatio string `json:"aspect_ratio"`

	// Features of Local Dream's own pipelines that the adapter does not
	// implement. They are rejected with a clear error instead of ignored.
	Ultrafix        bool            `json:"ultrafix"`
	ReferenceImages json.RawMessage `json:"reference_images"`
}

// parsedRequest is a validated /generate request.
type parsedRequest struct {
	engine.Request
	PreviewFormat string
	OutputFormat  string
}

// errJSON marks a body that is not valid JSON. Local Dream reports it as
// "Invalid JSON", and everything else as "Invalid Arg".
type errJSON struct{ err error }

func (e errJSON) Error() string { return e.err.Error() }

const maxSide = 4096

// parseOptions describes the current model, where parsing depends on it.
type parseOptions struct {
	// FixedCanvas is true for models Local Dream renders on a fixed
	// 1024×1024 canvas (SDXL); aspect_ratio applies to them only.
	FixedCanvas bool
}

func parseGenerate(data []byte, opts parseOptions) (parsedRequest, error) {
	var b generateBody
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&b); err != nil {
		return parsedRequest{}, errJSON{err}
	}
	if b.Prompt == nil {
		return parsedRequest{}, errors.New("Missing 'prompt'")
	}
	if *b.Prompt == "" {
		return parsedRequest{}, errors.New("Prompt empty")
	}
	if b.Ultrafix {
		return parsedRequest{}, errors.New("ultrafix is not supported by the adapter")
	}
	if len(b.ReferenceImages) > 0 && string(b.ReferenceImages) != "null" {
		return parsedRequest{}, errors.New("reference editing not available (disabled)")
	}

	r := parsedRequest{
		Request: engine.Request{
			Prompt:          *b.Prompt,
			NegativePrompt:  b.NegativePrompt,
			Steps:           valueOr(b.Steps, 20),
			CFG:             valueOr(b.CFG, 7.5),
			Scheduler:       valueOr(b.Scheduler, "dpm"),
			Width:           valueOr(b.Width, 512),
			Height:          valueOr(b.Height, 512),
			DenoiseStrength: valueOr(b.DenoiseStrength, 0.6),
			WantPreviews:    b.ShowDiffusionProcess,
			PreviewStride:   valueOr(b.ShowDiffusionStride, 1),
		},
		PreviewFormat: imageutil.SanitizeFormat(b.PreviewFormat),
		OutputFormat:  imageutil.SanitizeFormat(b.OutputFormat),
	}
	if r.PreviewStride < 1 {
		r.PreviewStride = 1
	}
	if b.Size != nil {
		r.Width, r.Height = *b.Size, *b.Size
	}
	if opts.FixedCanvas {
		// Like Local Dream (RequestParser.hpp): SDXL always renders a 1024
		// canvas, whatever width, height or size say; aspect_ratio shapes it.
		r.Width, r.Height = 1024, 1024
		if w, h, ok := aspectTargetSize(b.AspectRatio, 1024); ok {
			r.Width, r.Height = w, h
		}
	}

	seed, err := parseSeed(b.Seed)
	if err != nil {
		return parsedRequest{}, err
	}
	r.Seed = seed

	switch {
	case r.Steps < 1 || r.Steps > 150:
		return parsedRequest{}, fmt.Errorf("steps must be 1..150, got %d", r.Steps)
	case r.Width < 64 || r.Height < 64 || r.Width > maxSide || r.Height > maxSide:
		return parsedRequest{}, fmt.Errorf("size must be 64..%d, got %dx%d", maxSide, r.Width, r.Height)
	case r.Width%8 != 0 || r.Height%8 != 0:
		return parsedRequest{}, fmt.Errorf("width and height must be multiples of 8, got %dx%d", r.Width, r.Height)
	case r.DenoiseStrength < 0 || r.DenoiseStrength > 1:
		return parsedRequest{}, fmt.Errorf("denoise_strength must be 0..1, got %g", r.DenoiseStrength)
	case math.IsNaN(r.CFG) || r.CFG < 0:
		return parsedRequest{}, fmt.Errorf("cfg must not be negative, got %g", r.CFG)
	}

	if b.Image != nil {
		img, err := imageutil.DecodeBase64(*b.Image)
		if err != nil {
			return parsedRequest{}, fmt.Errorf("Err proc img: %w", err)
		}
		r.InitImage = imageutil.Resize(img, r.Width, r.Height)
	}
	if b.Mask != nil {
		if r.InitImage == nil {
			return parsedRequest{}, errors.New("mask requires image")
		}
		mask, err := imageutil.DecodeBase64(*b.Mask)
		if err != nil {
			return parsedRequest{}, fmt.Errorf("Err proc mask: %w", err)
		}
		r.Mask = imageutil.Resize(mask, r.Width, r.Height)
	}
	return r, nil
}

// parseSeed accepts a JSON number. A missing or negative seed picks a random
// one, as Local Dream does when the field is absent.
func parseSeed(n *json.Number) (uint32, error) {
	if n == nil {
		return randomSeed(), nil
	}
	v, err := n.Int64()
	if err != nil {
		f, ferr := n.Float64()
		if ferr != nil {
			return 0, fmt.Errorf("invalid seed %q", n.String())
		}
		v = int64(f)
	}
	if v < 0 {
		return randomSeed(), nil
	}
	return uint32(v), nil
}

func randomSeed() uint32 {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return binary.LittleEndian.Uint32(b[:])
}

// valueOr returns *p, or def when the field was missing from the JSON.
func valueOr[T any](p *T, def T) T {
	if p == nil {
		return def
	}
	return *p
}

// aspectTargetSize mirrors Local Dream's computeAspectTargetSize: for a
// non-square "W:H", the longest side is canvas and the other is scaled and
// aligned down to a multiple of 8. Square, empty or malformed ratios return
// ok == false, which keeps the requested size.
func aspectTargetSize(ratio string, canvas int) (w, h int, ok bool) {
	a, b, found := strings.Cut(ratio, ":")
	if !found {
		return 0, 0, false
	}
	rw, err1 := strconv.Atoi(a)
	rh, err2 := strconv.Atoi(b)
	if err1 != nil || err2 != nil || rw <= 0 || rh <= 0 || rw == rh {
		return 0, 0, false
	}
	if rw > rh {
		return canvas, max(canvas*rh/rw/8*8, 8), true
	}
	return max(canvas*rw/rh/8*8, 8), canvas, true
}

// ModelProfile is what the server knows about the model in use.
type ModelProfile struct {
	OneStep    bool // a one-step model such as SDXS: 1 step, CFG 1
	NativeSize int  // the size it was trained at: 512 (SD 1.5) or 1024 (SDXL); 0 if unknown
}

// settingsWarnings lists settings that usually give broken or poor images
// with this model.
func settingsWarnings(p ModelProfile, r engine.Request) []string {
	var out []string
	if p.OneStep && (r.Steps > 4 || r.CFG > 2) {
		out = append(out, fmt.Sprintf("this is a one-step model (SDXS): use 1 step and CFG 1; %d steps and CFG %g give broken images", r.Steps, r.CFG))
	}
	side := max(r.Width, r.Height)
	switch {
	case p.NativeSize >= 1024 && side < 768:
		out = append(out, fmt.Sprintf("SDXL works best at about 1024×1024; %d×%d usually looks poor", r.Width, r.Height))
	case p.NativeSize > 0 && p.NativeSize <= 512 && side > 1024:
		out = append(out, fmt.Sprintf("SD 1.5 models were trained at 512×512; at %d×%d they often repeat or break the subject (generate at 512 and upscale)", r.Width, r.Height))
	}
	return out
}

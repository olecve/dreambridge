// Package engine defines the image generation backends the adapter can
// forward API requests to.
package engine

import (
	"context"
	"errors"
	"fmt"
	"image"
)

// Request is one generation request, already parsed and validated from the
// API's /generate JSON body.
type Request struct {
	// ID is the request's ID (r42), for log lines about it.
	ID             string
	Prompt         string
	NegativePrompt string
	Steps          int
	CFG            float64
	Seed           uint32
	Width, Height  int
	// Scheduler uses the API's names: dpm, dpm_karras, euler, euler_karras,
	// euler_a, euler_a_karras, lcm, dpm_sde, dpm_sde_karras.
	Scheduler string

	// InitImage is set for img2img and inpainting. It is already resized to
	// Width x Height.
	InitImage image.Image
	// Mask is set for inpainting, resized to Width x Height. White marks the
	// area to repaint.
	Mask            image.Image
	DenoiseStrength float64

	// WantPreviews asks for intermediate images in progress callbacks.
	// Engines that cannot produce them send progress without an image.
	WantPreviews bool
	// PreviewStride sends a preview every N steps.
	PreviewStride int
}

// ProgressFunc reports that step of total steps is done. preview is nil when
// there is no intermediate image for this step. Returning an error, for
// example because the client hung up, aborts the generation.
type ProgressFunc func(step, total int, preview image.Image) error

// Result is a finished generation.
type Result struct {
	Image image.Image
	// Seed is the seed actually used.
	Seed uint32
	// FirstStepMs is the time until the first step finished, in milliseconds,
	// or 0 when the engine cannot measure it.
	FirstStepMs int64
}

// ErrNotSupported is returned by engines for features they do not have.
var ErrNotSupported = errors.New("not supported by this engine")

// ErrNotReady marks a Health error that is expected to clear by itself, for
// example while sd-server starts or loads its model. Other Health errors are
// failures that need the user.
var ErrNotReady = errors.New("not ready")

// NotReady returns an error that wraps ErrNotReady with a reason.
func NotReady(format string, a ...any) error {
	return &notReady{msg: fmt.Sprintf(format, a...)}
}

type notReady struct{ msg string }

func (e *notReady) Error() string        { return e.msg }
func (e *notReady) Is(target error) bool { return target == ErrNotReady }

// Revisioned is implemented by engines that can be replaced while serving
// (Switch). The revision changes with every replacement.
type Revisioned interface {
	Revision() uint64
}

// RevisionOf returns e's revision, or 0 for engines that never change.
func RevisionOf(e Engine) uint64 {
	if r, ok := e.(Revisioned); ok {
		return r.Revision()
	}
	return 0
}

// Upscaler is implemented by engines that can say whether Upscale works.
type Upscaler interface {
	CanUpscale() bool
}

// CanUpscale reports whether e supports Upscale.
func CanUpscale(e Engine) bool {
	u, ok := e.(Upscaler)
	return ok && u.CanUpscale()
}

// Engine generates images. Implementations need not be safe for concurrent
// Generate calls: the server serializes them, as Local Dream does.
type Engine interface {
	// Name is a short identifier shown in logs and in /info.
	Name() string
	// Health returns nil when the engine can accept requests.
	Health(ctx context.Context) error
	// Generate runs one request. progress is called from the goroutine that
	// called Generate, never concurrently.
	Generate(ctx context.Context, req Request, progress ProgressFunc) (Result, error)
	// Upscale enlarges an image 4x, matching Local Dream's /upscale.
	// upscalerPath is the client's X-Upscaler-Path header.
	Upscale(ctx context.Context, img image.Image, upscalerPath string) (image.Image, error)
}

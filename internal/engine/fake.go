package engine

import (
	"context"
	"hash/fnv"
	"image"
	"image/color"
	"math"
	"time"
)

// Fake is an engine that needs no model. It draws a deterministic pattern
// from the prompt and seed, and walks through the steps with a delay, so a
// client can test the whole protocol: progress events, previews, the final
// image, cancellation, img2img and inpainting.
type Fake struct {
	// StepDelay is the time each step takes.
	StepDelay time.Duration
}

func (f *Fake) Name() string { return "fake" }

func (f *Fake) Health(context.Context) error { return nil }

func (f *Fake) CanUpscale() bool { return true }

func (f *Fake) Generate(ctx context.Context, req Request, progress ProgressFunc) (Result, error) {
	start := time.Now()
	var firstStep time.Duration
	final := f.draw(req, 1)
	for step := 1; step <= req.Steps; step++ {
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-time.After(f.StepDelay):
		}
		if step == 1 {
			firstStep = time.Since(start)
		}
		var preview image.Image
		stride := max(req.PreviewStride, 1)
		if req.WantPreviews && step < req.Steps && step%stride == 0 {
			preview = f.draw(req, float64(step)/float64(req.Steps))
		}
		if err := progress(step, req.Steps, preview); err != nil {
			return Result{}, err
		}
	}
	return Result{Image: final, Seed: req.Seed, FirstStepMs: firstStep.Milliseconds()}, nil
}

// draw renders the pattern. done in (0, 1] blends from noise to the final
// picture, which makes previews look like a diffusion process.
func (f *Fake) draw(req Request, done float64) *image.NRGBA {
	h := fnv.New32a()
	h.Write([]byte(req.Prompt))
	ph := h.Sum32()
	hueA := float64(ph%360) / 360
	hueB := math.Mod(hueA+0.35+float64(req.Seed%97)/300, 1)
	cA, cB := hsv(hueA, 0.65, 0.95), hsv(hueB, 0.75, 0.55)

	img := image.NewNRGBA(image.Rect(0, 0, req.Width, req.Height))
	rng := req.Seed | 1
	cx := float64(req.Width) * (0.3 + float64(req.Seed%40)/100)
	cy := float64(req.Height) * (0.3 + float64((req.Seed/40)%40)/100)
	radius := float64(min(req.Width, req.Height)) * 0.28
	for y := 0; y < req.Height; y++ {
		for x := 0; x < req.Width; x++ {
			t := float64(y) / float64(max(req.Height-1, 1))
			c := lerp(cA, cB, t)
			if d := math.Hypot(float64(x)-cx, float64(y)-cy); d < radius {
				c = lerp(c, color.NRGBA{255, 255, 255, 255}, 0.55*(1-d/radius))
			}
			if req.InitImage != nil {
				init := color.NRGBAModel.Convert(req.InitImage.At(x, y)).(color.NRGBA)
				keep := 1 - req.DenoiseStrength
				if req.Mask != nil && luminance(req.Mask.At(x, y)) < 0.5 {
					keep = 1 // outside the mask: unchanged
				}
				c = lerp(c, init, keep)
			}
			if done < 1 {
				rng ^= rng << 13
				rng ^= rng >> 17
				rng ^= rng << 5
				n := uint8(rng)
				c = lerp(color.NRGBA{n, n, n, 255}, c, done)
			}
			p := img.PixOffset(x, y)
			img.Pix[p], img.Pix[p+1], img.Pix[p+2], img.Pix[p+3] = c.R, c.G, c.B, 255
		}
	}
	return img
}

// Upscale enlarges 4x with nearest-neighbor sampling. It is only meant to
// exercise the /upscale protocol.
func (f *Fake) Upscale(ctx context.Context, img image.Image, _ string) (image.Image, error) {
	b := img.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx()*4, b.Dy()*4))
	for y := 0; y < b.Dy()*4; y++ {
		if y%64 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		for x := 0; x < b.Dx()*4; x++ {
			out.Set(x, y, img.At(b.Min.X+x/4, b.Min.Y+y/4))
		}
	}
	return out, nil
}

func lerp(a, b color.NRGBA, t float64) color.NRGBA {
	m := func(x, y uint8) uint8 { return uint8(float64(x)*(1-t) + float64(y)*t + 0.5) }
	return color.NRGBA{m(a.R, b.R), m(a.G, b.G), m(a.B, b.B), 255}
}

func luminance(c color.Color) float64 {
	n := color.NRGBAModel.Convert(c).(color.NRGBA)
	return (0.299*float64(n.R) + 0.587*float64(n.G) + 0.114*float64(n.B)) / 255
}

func hsv(h, s, v float64) color.NRGBA {
	i := math.Floor(h * 6)
	f := h*6 - i
	p, q, t := v*(1-s), v*(1-f*s), v*(1-(1-f)*s)
	var r, g, b float64
	switch int(i) % 6 {
	case 0:
		r, g, b = v, t, p
	case 1:
		r, g, b = q, v, p
	case 2:
		r, g, b = p, v, t
	case 3:
		r, g, b = p, q, v
	case 4:
		r, g, b = t, p, v
	default:
		r, g, b = v, p, q
	}
	return color.NRGBA{uint8(r * 255), uint8(g * 255), uint8(b * 255), 255}
}

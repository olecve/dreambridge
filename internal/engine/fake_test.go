package engine

import (
	"context"
	"errors"
	"image"
	"image/color"
	"testing"
)

func fakeReq() Request {
	return Request{Prompt: "a cat", Steps: 4, Seed: 42, Width: 64, Height: 48, WantPreviews: true, PreviewStride: 2}
}

func TestFakeGenerate(t *testing.T) {
	var steps, previews int
	res, err := (&Fake{}).Generate(context.Background(), fakeReq(), func(step, total int, p image.Image) error {
		steps++
		if total != 4 {
			t.Errorf("total = %d", total)
		}
		if p != nil {
			previews++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if steps != 4 || previews != 1 { // stride 2: step 2 only; the last step has no preview
		t.Fatalf("steps = %d, previews = %d", steps, previews)
	}
	if b := res.Image.Bounds(); b.Dx() != 64 || b.Dy() != 48 || res.Seed != 42 {
		t.Fatalf("result = %v seed %d", b, res.Seed)
	}
}

func TestFakeIsDeterministic(t *testing.T) {
	noop := func(int, int, image.Image) error { return nil }
	a, _ := (&Fake{}).Generate(context.Background(), fakeReq(), noop)
	b, _ := (&Fake{}).Generate(context.Background(), fakeReq(), noop)
	if a.Image.At(10, 10) != b.Image.At(10, 10) {
		t.Fatal("same seed and prompt gave different images")
	}
}

func TestFakeProgressErrorAborts(t *testing.T) {
	boom := errors.New("client gone")
	_, err := (&Fake{}).Generate(context.Background(), fakeReq(), func(int, int, image.Image) error { return boom })
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestFakeInpaintKeepsUnmaskedArea(t *testing.T) {
	req := fakeReq()
	init := image.NewNRGBA(image.Rect(0, 0, 64, 48))
	mask := image.NewNRGBA(image.Rect(0, 0, 64, 48)) // all black: repaint nothing
	for i := range init.Pix {
		init.Pix[i] = 77
	}
	req.InitImage, req.Mask, req.DenoiseStrength = init, mask, 1
	res, err := (&Fake{}).Generate(context.Background(), req, func(int, int, image.Image) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if got := color.NRGBAModel.Convert(res.Image.At(5, 5)).(color.NRGBA); got.R != 77 {
		t.Fatalf("unmasked pixel changed: %v", got)
	}
}

func TestFakeUpscale(t *testing.T) {
	out, err := (&Fake{}).Upscale(context.Background(), image.NewNRGBA(image.Rect(0, 0, 5, 3)), "x")
	if err != nil {
		t.Fatal(err)
	}
	if b := out.Bounds(); b.Dx() != 20 || b.Dy() != 12 {
		t.Fatalf("size = %v", b)
	}
}

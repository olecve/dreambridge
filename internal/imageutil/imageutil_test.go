package imageutil

import (
	"encoding/base64"
	"image"
	"image/color"
	"testing"
)

func solid(w, h int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

func TestRawRoundTrip(t *testing.T) {
	src := solid(4, 3, color.NRGBA{10, 20, 30, 255})
	raw := RGB(src)
	if len(raw) != 4*3*3 {
		t.Fatalf("raw length = %d, want 36", len(raw))
	}
	back, err := FromRGB(raw, 4, 3)
	if err != nil {
		t.Fatal(err)
	}
	if got := back.NRGBAAt(2, 1); got != (color.NRGBA{10, 20, 30, 255}) {
		t.Fatalf("pixel = %v", got)
	}
}

func TestFromRGBSizeMismatch(t *testing.T) {
	if _, err := FromRGB(make([]byte, 10), 2, 2); err == nil {
		t.Fatal("expected size mismatch error")
	}
}

func TestEncodeDecodePNGAndDataURL(t *testing.T) {
	src := solid(8, 8, color.NRGBA{200, 100, 50, 255})
	b64, err := EncodeBase64(src, FormatPNG)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{b64, "data:image/png;base64," + b64} {
		img, err := DecodeBase64(in)
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds().Dx() != 8 {
			t.Fatalf("width = %d", img.Bounds().Dx())
		}
	}
}

func TestEncodeJPEGHasMagic(t *testing.T) {
	data, err := Encode(solid(8, 8, color.NRGBA{1, 2, 3, 255}), FormatJPEG)
	if err != nil {
		t.Fatal(err)
	}
	if data[0] != 0xFF || data[1] != 0xD8 {
		t.Fatalf("not a JPEG: % x", data[:2])
	}
}

func TestSanitizeFormat(t *testing.T) {
	for in, want := range map[string]string{"png": "png", "jpeg": "jpeg", "jpg": "raw", "": "raw"} {
		if got := SanitizeFormat(in); got != want {
			t.Errorf("SanitizeFormat(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResizeKeepsSolidColor(t *testing.T) {
	out := Resize(solid(3, 5, color.NRGBA{9, 99, 199, 255}), 16, 7)
	if out.Bounds().Dx() != 16 || out.Bounds().Dy() != 7 {
		t.Fatalf("size = %v", out.Bounds())
	}
	if got := out.NRGBAAt(15, 6); got != (color.NRGBA{9, 99, 199, 255}) {
		t.Fatalf("pixel = %v", got)
	}
}

func TestDecodeBase64Invalid(t *testing.T) {
	if _, err := DecodeBase64("!!!"); err == nil {
		t.Fatal("expected base64 error")
	}
	if _, err := DecodeBase64(base64.StdEncoding.EncodeToString([]byte("not an image"))); err == nil {
		t.Fatal("expected decode error")
	}
}

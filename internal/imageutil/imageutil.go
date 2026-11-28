// Package imageutil converts images between the formats the Local Dream
// protocol uses on the wire: base64 "raw" RGB bytes, PNG and JPEG.
package imageutil

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
)

// Format names as used in the "format", "preview_format" and "output_format"
// fields of the Local Dream /generate protocol.
const (
	FormatRaw  = "raw"
	FormatPNG  = "png"
	FormatJPEG = "jpeg"
)

// SanitizeFormat mirrors Local Dream's RequestParser: anything other than
// "jpeg" or "png" falls back to "raw".
func SanitizeFormat(f string) string {
	if f == FormatJPEG || f == FormatPNG {
		return f
	}
	return FormatRaw
}

// RGB returns the image as tightly packed 8-bit RGB bytes, row by row.
// This is the "raw" format Local Dream clients decode with channels = 3.
func RGB(img image.Image) []byte {
	b := img.Bounds()
	out := make([]byte, 0, b.Dx()*b.Dy()*3)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			out = append(out, c.R, c.G, c.B)
		}
	}
	return out
}

// FromRGB builds an image from tightly packed RGB bytes.
func FromRGB(data []byte, width, height int) (*image.NRGBA, error) {
	if width <= 0 || height <= 0 {
		return nil, fmt.Errorf("invalid size %dx%d", width, height)
	}
	if len(data) != width*height*3 {
		return nil, fmt.Errorf("image data size mismatch: expected %d bytes, got %d", width*height*3, len(data))
	}
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for i, p := 0, 0; i < len(data); i, p = i+3, p+4 {
		img.Pix[p], img.Pix[p+1], img.Pix[p+2], img.Pix[p+3] = data[i], data[i+1], data[i+2], 255
	}
	return img, nil
}

// Encode returns the image in the given wire format, before base64.
func Encode(img image.Image, format string) ([]byte, error) {
	switch SanitizeFormat(format) {
	case FormatPNG:
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	case FormatJPEG:
		var buf bytes.Buffer
		// Local Dream encodes results at quality 95.
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	default:
		return RGB(img), nil
	}
}

// EncodeBase64 is Encode followed by standard base64.
func EncodeBase64(img image.Image, format string) (string, error) {
	data, err := Encode(img, format)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

// DecodeBase64 decodes a base64 PNG or JPEG. A "data:image/...;base64,"
// prefix is accepted, since browser clients often send one.
func DecodeBase64(s string) (image.Image, error) {
	if i := strings.Index(s, ";base64,"); i >= 0 && strings.HasPrefix(s, "data:") {
		s = s[i+len(";base64,"):]
	}
	data, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("invalid base64: %w", err)
	}
	// Check the size from the header first: a small file can describe a huge
	// image, and decoding it would allocate width × height × 4 bytes.
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}
	if int64(cfg.Width)*int64(cfg.Height) > MaxPixels {
		return nil, fmt.Errorf("image too large: %dx%d (at most %d megapixels)", cfg.Width, cfg.Height, MaxPixels/1_000_000)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}
	return img, nil
}

// MaxPixels is the largest image DecodeBase64 accepts, 64 megapixels:
// far above what diffusion models use, small enough to decode safely.
const MaxPixels = 64_000_000

// Resize scales the image to width x height with bilinear filtering.
// Local Dream resizes img2img inputs and masks to the requested size the
// same way, so the engines always receive images of the target size.
func Resize(src image.Image, width, height int) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, width, height))
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw == 0 || sh == 0 {
		return dst
	}
	at := func(x, y int) color.NRGBA {
		return color.NRGBAModel.Convert(src.At(sb.Min.X+x, sb.Min.Y+y)).(color.NRGBA)
	}
	for y := 0; y < height; y++ {
		fy := (float64(y)+0.5)*float64(sh)/float64(height) - 0.5
		y0, wy := split(fy, sh)
		y1 := min(y0+1, sh-1)
		for x := 0; x < width; x++ {
			fx := (float64(x)+0.5)*float64(sw)/float64(width) - 0.5
			x0, wx := split(fx, sw)
			x1 := min(x0+1, sw-1)
			c00, c10, c01, c11 := at(x0, y0), at(x1, y0), at(x0, y1), at(x1, y1)
			mix := func(a, b, c, d uint8) uint8 {
				top := float64(a)*(1-wx) + float64(b)*wx
				bot := float64(c)*(1-wx) + float64(d)*wx
				return uint8(top*(1-wy) + bot*wy + 0.5)
			}
			p := dst.PixOffset(x, y)
			dst.Pix[p+0] = mix(c00.R, c10.R, c01.R, c11.R)
			dst.Pix[p+1] = mix(c00.G, c10.G, c01.G, c11.G)
			dst.Pix[p+2] = mix(c00.B, c10.B, c01.B, c11.B)
			dst.Pix[p+3] = mix(c00.A, c10.A, c01.A, c11.A)
		}
	}
	return dst
}

// split clamps a source coordinate and returns its integer cell and the
// fractional weight toward the next cell.
func split(f float64, size int) (int, float64) {
	if f <= 0 {
		return 0, 0
	}
	i := int(f)
	if i >= size-1 {
		return size - 1, 0
	}
	return i, f - float64(i)
}

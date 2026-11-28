package engine

import (
	"context"
	"errors"
	"image"
	"testing"
)

func TestSwitch(t *testing.T) {
	var s Switch
	ctx := context.Background()
	if err := s.Health(ctx); !errors.Is(err, ErrNoEngine) || s.Name() != "none" {
		t.Fatalf("empty switch: %v %s", err, s.Name())
	}
	loading := errors.New("loading model")
	s.Set(nil, loading)
	if err := s.Health(ctx); !errors.Is(err, loading) {
		t.Fatalf("reason not returned: %v", err)
	}
	if _, err := s.Generate(ctx, Request{}, nil); !errors.Is(err, loading) {
		t.Fatalf("generate while loading: %v", err)
	}

	s.Set(&Fake{}, nil)
	if err := s.Health(ctx); err != nil || s.Name() != "fake" {
		t.Fatalf("fake: %v %s", err, s.Name())
	}
	res, err := s.Generate(ctx, Request{Prompt: "x", Steps: 1, Width: 8, Height: 8}, func(int, int, image.Image) error { return nil })
	if err != nil || res.Image.Bounds().Dx() != 8 {
		t.Fatalf("generate: %v", err)
	}
	if _, err := s.Upscale(ctx, image.NewNRGBA(image.Rect(0, 0, 2, 2)), ""); err != nil {
		t.Fatalf("upscale: %v", err)
	}
}

func TestSwitchRevisionChangesOnSet(t *testing.T) {
	var s Switch
	r0 := s.Revision()
	s.Set(&Fake{}, nil)
	r1 := s.Revision()
	s.Set(&Fake{}, nil)
	if r1 == r0 || s.Revision() == r1 || RevisionOf(&s) != s.Revision() || RevisionOf(&Fake{}) != 0 {
		t.Fatalf("revisions %d %d %d", r0, r1, s.Revision())
	}
}

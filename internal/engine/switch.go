package engine

import (
	"context"
	"image"
	"sync"
)

// ErrNoEngine is returned while no engine is set, for example while the user
// picks a model or while a model loads.
var ErrNoEngine = NotReady("no model selected yet")

// Switch is an Engine that forwards to another engine, which can be replaced
// while the server keeps running. The TUI uses it to change models without
// closing the ports clients are connected to.
type Switch struct {
	mu     sync.RWMutex
	cur    Engine
	reason error // returned by Health and Generate while cur is nil
	rev    uint64
}

// Revision changes every time Set is called. A request that saw one
// revision must not run on another, because that is a different model.
func (s *Switch) Revision() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.rev
}

// Set replaces the engine. A nil engine makes calls fail with reason, or
// with ErrNoEngine when reason is nil.
func (s *Switch) Set(e Engine, reason error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cur, s.reason = e, reason
	s.rev++
}

// Current returns the engine in use, or nil.
func (s *Switch) Current() Engine {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cur
}

func (s *Switch) get() (Engine, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cur == nil {
		if s.reason != nil {
			return nil, s.reason
		}
		return nil, ErrNoEngine
	}
	return s.cur, nil
}

func (s *Switch) Name() string {
	if e := s.Current(); e != nil {
		return e.Name()
	}
	return "none"
}

// CanUpscale reports whether the current engine supports Upscale.
func (s *Switch) CanUpscale() bool {
	e := s.Current()
	return e != nil && CanUpscale(e)
}

func (s *Switch) Health(ctx context.Context) error {
	e, err := s.get()
	if err != nil {
		return err
	}
	return e.Health(ctx)
}

func (s *Switch) Generate(ctx context.Context, req Request, progress ProgressFunc) (Result, error) {
	e, err := s.get()
	if err != nil {
		return Result{}, err
	}
	return e.Generate(ctx, req, progress)
}

func (s *Switch) Upscale(ctx context.Context, img image.Image, path string) (image.Image, error) {
	e, err := s.get()
	if err != nil {
		return nil, err
	}
	return e.Upscale(ctx, img, path)
}

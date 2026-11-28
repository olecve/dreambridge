package server

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"time"
)

// RequestInfo describes one finished HTTP request.
type RequestInfo struct {
	ID string // "r42", also in the request's log lines
	// Listener is the port the request arrived on: "generation" or "control".
	Listener string
	RemoteIP string
	Method   string
	Path     string
	Status   int
	// Outcome is set when the request failed after the status was sent, for
	// example a generation that ended with an error event: "failed: …".
	Outcome string
	Took    time.Duration
}

// Events receives what happens on the server, for example to show it in a
// terminal dashboard. Implementations must be safe for concurrent use.
type Events interface {
	// Request is called after each HTTP request, except CORS preflights.
	Request(RequestInfo)
	// ModelSelected is called when a client selects a model on the control port.
	ModelSelected(modelID string, width, height int, err error)
	// GenerateStart is called when a generation starts running.
	GenerateStart(prompt string, width, height, steps int)
	// GenerateProgress is called after each finished step.
	GenerateProgress(step, total int)
	// GenerateDone is called when a generation ends. err is nil on success.
	GenerateDone(t Timing, err error)
	// SettingsWarning is called when a request's settings do not suit the
	// model, for example 20 steps on a one-step model. The request still runs.
	SettingsWarning(msg string)
}

// UpscaleFailures is an optional part of Events: UpscaleFailed is called
// with the request ID when /upscale fails in the engine.
type UpscaleFailures interface {
	UpscaleFailed(id string, err error)
}

// Timing breaks down where a generation's time went.
type Timing struct {
	Queue       time.Duration // waiting for an earlier generation to finish
	Engine      time.Duration // the engine's work (generation_time_ms), without Progress
	Progress    time.Duration // encoding previews and writing progress events to the client
	Encode      time.Duration // encoding the result image
	Send        time.Duration // writing the result to the client
	FirstStepMs int64         // time to the first step, when the engine reports it
}

// Total is the time from the request's arrival to the result being sent.
func (t Timing) Total() time.Duration { return t.Queue + t.Engine + t.Progress + t.Encode + t.Send }

// NoEvents ignores all events.
type NoEvents struct{}

func (NoEvents) Request(RequestInfo)                   {}
func (NoEvents) ModelSelected(string, int, int, error) {}
func (NoEvents) GenerateStart(string, int, int, int)   {}
func (NoEvents) GenerateProgress(int, int)             {}
func (NoEvents) GenerateDone(Timing, error)            {}
func (NoEvents) SettingsWarning(string)                {}

func eventsOrNoop(e Events) Events {
	if e == nil {
		return NoEvents{}
	}
	return e
}

var requestCounter atomic.Uint64

type requestIDKey struct{}

// requestID returns the ID withRequestEvents gave r, or "-".
func requestID(r *http.Request) string {
	if id, ok := r.Context().Value(requestIDKey{}).(string); ok {
		return id
	}
	return "-"
}

// withRequestEvents gives every request an ID and reports it to ev when it
// ends, with the listener it arrived on. CORS preflights are reported too
// (they show that a device reached the port), without an ID.
func withRequestEvents(listener string, ev Events, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			ip = r.RemoteAddr
		}
		if r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			ev.Request(RequestInfo{Listener: listener, RemoteIP: ip, Method: r.Method, Path: r.URL.Path, Status: http.StatusNoContent})
			return
		}
		id := fmt.Sprintf("r%d", requestCounter.Add(1))
		r = r.WithContext(context.WithValue(r.Context(), requestIDKey{}, id))
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		ev.Request(RequestInfo{
			ID: id, Listener: listener, RemoteIP: ip, Method: r.Method, Path: r.URL.Path,
			Status: rec.status, Outcome: rec.outcome, Took: time.Since(start),
		})
	})
}

// setOutcome records how a request ended after its status was sent.
func setOutcome(w http.ResponseWriter, outcome string) {
	if rec, ok := w.(*statusRecorder); ok {
		rec.outcome = outcome
	}
}

// statusRecorder remembers the response status. It forwards Flush and Unwrap,
// so server-sent events keep streaming through it.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	outcome     string
}

func (s *statusRecorder) WriteHeader(code int) {
	if !s.wroteHeader {
		s.status, s.wroteHeader = code, true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	s.wroteHeader = true
	return s.ResponseWriter.Write(b)
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

package server

import (
	"net"
	"net/http"
	"time"
)

// Events receives what happens on the server, for example to show it in a
// terminal dashboard. Implementations must be safe for concurrent use.
type Events interface {
	// Request is called after each HTTP request, except CORS preflights.
	Request(remoteIP, method, path string, status int, took time.Duration)
	// ModelSelected is called when a client selects a model on the control port.
	ModelSelected(modelID string, width, height int, err error)
	// GenerateStart is called when a generation starts running.
	GenerateStart(prompt string, width, height, steps int)
	// GenerateProgress is called after each finished step.
	GenerateProgress(step, total int)
	// GenerateDone is called when a generation ends. err is nil on success.
	GenerateDone(took time.Duration, firstStepMs int64, err error)
}

// NoEvents ignores all events.
type NoEvents struct{}

func (NoEvents) Request(string, string, string, int, time.Duration) {}
func (NoEvents) ModelSelected(string, int, int, error)              {}
func (NoEvents) GenerateStart(string, int, int, int)                {}
func (NoEvents) GenerateProgress(int, int)                          {}
func (NoEvents) GenerateDone(time.Duration, int64, error)           {}

func eventsOrNoop(e Events) Events {
	if e == nil {
		return NoEvents{}
	}
	return e
}

// withRequestEvents reports every non-preflight request to ev.
func withRequestEvents(ev Events, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		ip, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			ip = r.RemoteAddr
		}
		ev.Request(ip, r.Method, r.URL.Path, rec.status, time.Since(start))
	})
}

// statusRecorder remembers the response status. It forwards Flush and Unwrap,
// so server-sent events keep streaming through it.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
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

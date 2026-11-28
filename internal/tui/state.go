package tui

import (
	"bytes"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/olecve/dreambridge/internal/server"
)

const (
	maxLogLines     = 2000
	maxRequestLines = 50
)

// State collects what the dashboard shows. It implements server.Events and
// is safe for concurrent use.
type State struct {
	mu  sync.Mutex
	now func() time.Time

	// Engine health, refreshed by the dashboard.
	healthErr   error
	healthKnown bool
	readySince  time.Time

	// Current generation.
	busy                 bool
	prompt               string
	width, height, steps int
	step, total          int
	jobStart             time.Time

	// Last finished generation.
	lastDone      time.Time
	lastTook      time.Duration
	lastFirstMs   int64
	lastErr       string
	lastTiming    server.Timing
	lastSize      string
	lastSteps     int
	done, failed  int
	selected      string
	selectedAt    time.Time
	selectedError string

	requests  []string
	logs      []string
	warning   string // the latest settings warning
	warningAt time.Time
	clients   map[string]*clientSeen // other devices, by IP
	partial   []byte                 // log output not yet ending in a newline
}

// NewState returns an empty State.
func NewState() *State {
	return &State{now: time.Now}
}

// SetHealth records the latest engine health check.
func (s *State) SetHealth(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil && (s.healthErr != nil || !s.healthKnown) {
		s.readySince = s.now()
	}
	s.healthErr, s.healthKnown = err, true
}

// clientSeen is when another device last reached each port.
type clientSeen struct {
	control, generation time.Time
}

// controlPaths are the control port's routes; everything else is the
// generation port.
var controlPaths = map[string]bool{"/info": true, "/models": true, "/select": true, "/status": true, "/stop": true}

func (s *State) Request(r server.RequestInfo) {
	if !isLoopback(r.RemoteIP) {
		s.mu.Lock()
		if s.clients == nil {
			s.clients = map[string]*clientSeen{}
		}
		c := s.clients[r.RemoteIP]
		if c == nil {
			c = &clientSeen{}
			s.clients[r.RemoteIP] = c
		}
		if controlPaths[r.Path] {
			c.control = s.now()
		} else {
			c.generation = s.now()
		}
		s.mu.Unlock()
	}
	// /health and /status are polled several times a second; showing them
	// would push the interesting requests off the screen.
	if (r.Path == "/health" || r.Path == "/status") && r.Status < 400 {
		return
	}
	ip := r.RemoteIP
	if ip == "::1" || ip == "127.0.0.1" {
		ip = "localhost"
	}
	line := fmt.Sprintf("%s  %-5s %-15s %-4s %-10s %d  %s",
		s.clock(), r.ID, ip, r.Method, r.Path, r.Status, roundDur(r.Took))
	if r.Outcome != "" {
		line += "  " + r.Outcome
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = appendCapped(s.requests, line, maxRequestLines)
}

func (s *State) ModelSelected(modelID string, width, height int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.selected = fmt.Sprintf("%s %dx%d", modelID, width, height)
	s.selectedAt = s.now()
	s.selectedError = ""
	if err != nil {
		s.selectedError = err.Error()
	}
}

func (s *State) SettingsWarning(msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.warning, s.warningAt = msg, s.now()
}

func (s *State) GenerateStart(prompt string, width, height, steps int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy, s.prompt, s.width, s.height, s.steps = true, prompt, width, height, steps
	s.step, s.total, s.jobStart = 0, steps, s.now()
}

func (s *State) GenerateProgress(step, total int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.step, s.total = step, total
}

func (s *State) GenerateDone(t server.Timing, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy = false
	s.lastDone, s.lastTook, s.lastFirstMs, s.lastTiming = s.now(), t.Total(), t.FirstStepMs, t
	s.lastSize, s.lastSteps = fmt.Sprintf("%dx%d", s.width, s.height), s.steps
	if err != nil {
		s.lastErr = err.Error()
		s.failed++
	} else {
		s.lastErr = ""
		s.done++
	}
}

// Write adds log output, line by line. Use it as the destination for the
// logger and for sd-server's output.
func (s *State) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data := append(s.partial, p...)
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimRight(string(data[:i]), "\r")
		data = data[i+1:]
		if strings.TrimSpace(line) != "" {
			s.logs = appendCapped(s.logs, line, maxLogLines)
		}
	}
	s.partial = append(s.partial[:0], data...)
	return len(p), nil
}

// LastLogs returns up to n of the most recent log lines, oldest first.
func (s *State) LastLogs(n int) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return lastN(s.logs, n)
}

func (s *State) clock() string { return s.now().Format("15:04:05") }

func isLoopback(ip string) bool {
	return ip == "::1" || strings.HasPrefix(ip, "127.") || ip == "localhost"
}

// clientLine is one device in the dashboard: "IP (control 12:01:02, …)".
type clientLine struct {
	ip                  string
	control, generation time.Time
}

// snapshot is a copy of State that rendering can read without locking.
type snapshot struct {
	now                   time.Time
	healthErr             error
	healthKnown           bool
	readySince            time.Time
	busy                  bool
	prompt                string
	width, height, steps  int
	step, total           int
	jobStart              time.Time
	lastDone              time.Time
	lastTook              time.Duration
	lastFirstMs           int64
	lastErr               string
	lastTiming            server.Timing
	lastSize              string
	lastSteps             int
	done, failed          int
	selected, selectedErr string
	selectedAt            time.Time
	requests, logs        []string
	clients               []clientLine // newest first
	warning               string
	warningAt             time.Time
}

func (s *State) snapshot() snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return snapshot{
		now: s.now(), healthErr: s.healthErr, healthKnown: s.healthKnown, readySince: s.readySince,
		busy: s.busy, prompt: s.prompt, width: s.width, height: s.height, steps: s.steps,
		step: s.step, total: s.total, jobStart: s.jobStart,
		lastDone: s.lastDone, lastTook: s.lastTook, lastFirstMs: s.lastFirstMs, lastErr: s.lastErr, lastTiming: s.lastTiming,
		lastSize: s.lastSize, lastSteps: s.lastSteps, done: s.done, failed: s.failed,
		selected: s.selected, selectedErr: s.selectedError, selectedAt: s.selectedAt,
		requests: append([]string(nil), s.requests...), logs: append([]string(nil), s.logs...),
		clients: s.clientLines(), warning: s.warning, warningAt: s.warningAt,
	}
}

// clientLines lists the other devices, most recently seen first.
func (s *State) clientLines() []clientLine {
	var out []clientLine
	for ip, c := range s.clients {
		out = append(out, clientLine{ip, c.control, c.generation})
	}
	last := func(c clientLine) time.Time {
		if c.control.After(c.generation) {
			return c.control
		}
		return c.generation
	}
	sort.Slice(out, func(i, j int) bool { return last(out[i]).After(last(out[j])) })
	return out
}

func appendCapped(list []string, line string, max int) []string {
	list = append(list, line)
	if len(list) > max {
		list = append(list[:0], list[len(list)-max:]...)
	}
	return list
}

func lastN(list []string, n int) []string {
	if n <= 0 {
		return nil
	}
	if len(list) > n {
		list = list[len(list)-n:]
	}
	return append([]string(nil), list...)
}

func roundDur(d time.Duration) string {
	switch {
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	default:
		return d.Round(time.Second).String()
	}
}

var _ io.Writer = (*State)(nil)

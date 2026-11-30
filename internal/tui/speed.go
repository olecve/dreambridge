package tui

import "time"

// speedWindow is how far back the download speed looks.
const speedWindow = 5 * time.Second

// speedMeter measures the current download speed from recent progress
// readings. Bytes a resumed download already had come with its first
// reading, so they never count as speed.
type speedMeter struct {
	samples []speedSample
}

type speedSample struct {
	at   time.Time
	done int64
}

// add records that done bytes were reached at time at.
func (s *speedMeter) add(at time.Time, done int64) {
	if n := len(s.samples); n > 0 && done < s.samples[n-1].done {
		// A retry started the file over: measure from here, or the drop
		// would show as a negative speed.
		s.samples = s.samples[:0]
	}
	s.samples = append(s.samples, speedSample{at, done})
	s.trim(at)
}

// trim drops readings older than the window, keeping one before it as the
// starting point.
func (s *speedMeter) trim(now time.Time) {
	i := 0
	for i+1 < len(s.samples) && now.Sub(s.samples[i+1].at) >= speedWindow {
		i++
	}
	s.samples = s.samples[i:]
}

// rate returns bytes per second over the window ending now, and whether
// there is enough to tell. Measured up to now, not the last reading, the
// speed falls toward zero when the download stalls.
func (s *speedMeter) rate(now time.Time) (float64, bool) {
	if len(s.samples) < 2 {
		return 0, false
	}
	first, last := s.samples[0], s.samples[len(s.samples)-1]
	if now.Sub(last.at) >= speedWindow {
		return 0, true // nothing arrived in the whole window: stalled
	}
	secs := now.Sub(first.at).Seconds()
	if secs < 0.5 {
		return 0, false
	}
	return float64(last.done-first.done) / secs, true
}

package tui

import (
	"context"
	"os"
	"strings"
	"sync"
	"time"
)

// Dashboard redraws the screen from a State a few times per second.
type Dashboard struct {
	Out   *os.File
	Info  Info
	State *State
	// Health is polled every few seconds; nil means always healthy.
	Health func(context.Context) error

	stopOnce sync.Once
	cancel   context.CancelFunc
	done     chan struct{}
}

const (
	enterAltScreen = "\x1b[?1049h\x1b[?25l" // alternate screen, hide cursor
	leaveAltScreen = "\x1b[?25h\x1b[?1049l" // show cursor, main screen
	cursorHome     = "\x1b[H"
	clearToEOL     = "\x1b[K"
	clearToEnd     = "\x1b[J"
)

// Start switches to the alternate screen and draws until Stop is called.
func (d *Dashboard) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	d.done = make(chan struct{})
	d.Out.WriteString(enterAltScreen)
	go d.pollHealth(ctx)
	go d.loop(ctx)
}

// Stop restores the normal screen. It is safe to call more than once.
func (d *Dashboard) Stop() {
	d.stopOnce.Do(func() {
		if d.cancel == nil {
			return
		}
		d.cancel()
		<-d.done
		d.Out.WriteString(leaveAltScreen)
	})
}

func (d *Dashboard) loop(ctx context.Context) {
	defer close(d.done)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		d.draw()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (d *Dashboard) draw() {
	cols, rows := termSize(d.Out)
	lines := render(d.Info, d.State.snapshot(), cols, rows)
	var b strings.Builder
	b.WriteString(cursorHome)
	for i, l := range lines {
		b.WriteString(l)
		b.WriteString(clearToEOL)
		if i < len(lines)-1 {
			b.WriteString("\r\n")
		}
	}
	b.WriteString(clearToEnd)
	d.Out.WriteString(b.String())
}

func (d *Dashboard) pollHealth(ctx context.Context) {
	if d.Health == nil {
		d.State.SetHealth(nil)
		return
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := d.Health(hctx)
		cancel()
		if ctx.Err() != nil {
			return
		}
		d.State.SetHealth(err)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

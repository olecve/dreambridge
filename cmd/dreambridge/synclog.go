package main

import (
	"bytes"
	"os"
	"sync"
	"time"
)

// syncedFile writes the log file so its lines survive a crash of the whole
// computer: the operating system keeps written data in memory for a while,
// and a crash loses it. Warnings and errors are flushed to disk at once,
// other lines at most a second later.
type syncedFile struct {
	mu    sync.Mutex
	f     *os.File
	dirty bool
	last  time.Time
	stop  chan struct{}
}

const syncEvery = time.Second

func newSyncedFile(f *os.File) *syncedFile {
	s := &syncedFile{f: f, stop: make(chan struct{})}
	go s.flushLoop()
	return s
}

func (s *syncedFile) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.f.Write(p)
	s.dirty = true
	if bytes.Contains(p, []byte("level=ERROR")) || bytes.Contains(p, []byte("level=WARN")) || time.Since(s.last) >= syncEvery {
		s.syncLocked()
	}
	return n, err
}

func (s *syncedFile) syncLocked() {
	if s.dirty {
		_ = s.f.Sync()
		s.dirty, s.last = false, time.Now()
	}
}

// flushLoop flushes lines that came in after the last flush, so quiet
// periods do not leave the newest lines only in memory.
func (s *syncedFile) flushLoop() {
	tick := time.NewTicker(syncEvery)
	defer tick.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-tick.C:
			s.mu.Lock()
			s.syncLocked()
			s.mu.Unlock()
		}
	}
}

// Close flushes and closes the file.
func (s *syncedFile) Close() error {
	close(s.stop)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncLocked()
	return s.f.Close()
}

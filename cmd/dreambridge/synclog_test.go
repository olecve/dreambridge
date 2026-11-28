package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSyncedFileWritesThrough(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.log")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	s := newSyncedFile(f)
	s.Write([]byte("time=1 level=INFO msg=one\n"))
	s.Write([]byte("time=2 level=ERROR msg=two\n"))
	time.Sleep(syncEvery + 200*time.Millisecond) // the flush loop runs
	s.Write([]byte("time=3 level=INFO msg=three\n"))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "time=1 level=INFO msg=one\ntime=2 level=ERROR msg=two\ntime=3 level=INFO msg=three\n" {
		t.Fatalf("log = %q", data)
	}
}

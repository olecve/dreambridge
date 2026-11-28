package main

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

// deadPID returns the PID of a process that has exited.
func deadPID(t *testing.T) int {
	name, args := "true", []string{}
	if runtime.GOOS == "windows" {
		name, args = "cmd", []string{"/c", "exit"}
	}
	cmd := exec.Command(name, args...)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

func TestUncleanExitDetection(t *testing.T) {
	testLogDir = t.TempDir()
	defer func() { testLogDir = "" }()

	if _, unclean := previousUncleanExit(); unclean {
		t.Fatal("no marker must not count as unclean")
	}

	// A marker left by a process that is gone: the previous run ended abruptly.
	writeMarker(runMarker{PID: deadPID(t), Started: time.Date(2026, 11, 28, 12, 31, 0, 0, time.Local), Model: "/m/sd15.safetensors"})
	prev, unclean := previousUncleanExit()
	if !unclean || !strings.Contains(prev.describe(), "model sd15.safetensors, normal mode") {
		t.Fatalf("unclean %v, %q", unclean, prev.describe())
	}

	// A marker of a process that still runs belongs to another dreambridge.
	writeMarker(runMarker{PID: os.Getppid(), Started: time.Now()})
	if _, unclean := previousUncleanExit(); unclean {
		t.Fatal("a running process's marker counted as unclean")
	}

	// removeMarker leaves other runs' markers alone, and removes its own.
	removeMarker()
	if _, ok := readMarker(); !ok {
		t.Fatal("removed another run's marker")
	}
	writeMarker(runMarker{PID: os.Getpid(), Started: time.Now()})
	removeMarker()
	if _, ok := readMarker(); ok {
		t.Fatal("own marker not removed")
	}
}

func TestLiveLog(t *testing.T) {
	testLogDir = t.TempDir()
	defer func() { testLogDir = "" }()
	if liveLog() != "" {
		t.Fatal("no marker, no live log")
	}
	writeMarker(runMarker{PID: deadPID(t), LogPath: "/logs/dead.log"})
	if l := liveLog(); l != "" {
		t.Fatalf("a dead run's log is live: %q", l)
	}
	other := exec.Command("sleep", "5")
	if runtime.GOOS == "windows" {
		other = exec.Command("ping", "-n", "6", "127.0.0.1")
	}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer other.Process.Kill()
	writeMarker(runMarker{PID: other.Process.Pid, LogPath: "/logs/live.log"})
	if l := liveLog(); l != "/logs/live.log" {
		t.Fatalf("live log %q", l)
	}
}

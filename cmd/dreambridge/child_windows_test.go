//go:build windows

package main

import (
	"os/exec"
	"testing"
	"time"
)

// TestJobObjectKillsChild closes the job handle, as Windows does when
// dreambridge exits, and checks the child process is gone.
func TestJobObjectKillsChild(t *testing.T) {
	cmd := exec.Command("ping", "-n", "60", "127.0.0.1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	release, err := ownChild(cmd)
	if err != nil {
		cmd.Process.Kill()
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	release()
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		cmd.Process.Kill()
		t.Fatal("the child was still running after its job closed")
	}
}

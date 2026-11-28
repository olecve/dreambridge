//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/olecve/dreambridge/internal/tui"
)

// TestStatusDoesNotWaitForAStoppingProcess switches away from an sd-server
// that ignores the stop signal, and checks the dashboard's Status call is
// answered at once meanwhile.
func TestStatusDoesNotWaitForAStoppingProcess(t *testing.T) {
	stubborn := filepath.Join(t.TempDir(), "sd-server")
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("needs perl for a process that ignores SIGTERM")
	}
	// The stub creates a marker once it ignores SIGTERM. Starting a new
	// executable can take a while (macOS scans new files), so the test waits
	// for the marker instead of guessing a delay.
	marker := filepath.Join(filepath.Dir(stubborn), "running")
	os.WriteFile(stubborn, []byte("#!"+perl+"\n$SIG{TERM} = 'IGNORE'; open(my $f, '>', '"+marker+"'); close($f); sleep 1 while 1;\n"), 0o755)
	old := stopGrace
	stopGrace = 2 * time.Second
	defer func() { stopGrace = old }()

	b := testBridge(t)
	b.base.sdServerBin = stubborn
	b.base.sdURL = "http://127.0.0.1:" + strconv.Itoa(freePort(t))
	if err := b.Use(tui.Choice{ModelPath: "/models/m.gguf"}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the stub sd-server did not start")
		}
	}

	done := make(chan error, 1)
	go func() { done <- b.Use(tui.Choice{Fake: true}) }()
	time.Sleep(300 * time.Millisecond) // Use is now waiting for the process

	start := time.Now()
	st := b.Status()
	if took := time.Since(start); took > 200*time.Millisecond {
		t.Fatalf("Status took %s while a process was stopping", took)
	}
	_ = st
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took < time.Second {
		t.Fatalf("the switch took only %s: the process did not ignore SIGTERM, so the test proved nothing", took)
	}
	if b.Status().Engine != "fake" {
		t.Fatalf("engine after the switch: %s", b.Status().Engine)
	}
}

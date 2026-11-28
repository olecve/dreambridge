//go:build !windows

package main

import (
	"context"
	"errors"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/olecve/dreambridge/internal/diag"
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

// TestChildThatExitsAtOnceIsNotShownReady starts an "sd-server" that exits
// immediately, and checks the crash stays visible.
func TestChildThatExitsAtOnceIsNotShownReady(t *testing.T) {
	quitter := filepath.Join(t.TempDir(), "sd-server")
	os.WriteFile(quitter, []byte("#!/bin/sh\necho 'fatal: cannot load model' >&2\nexit 3\n"), 0o755)
	b := testBridge(t)
	b.base.sdServerBin = quitter
	b.base.sdURL = "http://127.0.0.1:" + strconv.Itoa(freePort(t))
	if err := b.Use(tui.Choice{ModelPath: "/models/broken.gguf"}); err != nil {
		t.Fatal(err)
	}
	var fails []diagFailure
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if fails = failuresOf(b); len(fails) > 0 {
			break
		}
	}
	if len(fails) != 1 || fails[0].kind != "crash" || fails[0].model != "broken.gguf" {
		t.Fatalf("failures %+v", fails)
	}
	time.Sleep(100 * time.Millisecond)
	if err := b.Health(context.Background()); err == nil || !strings.Contains(err.Error(), "exited") {
		t.Fatalf("health after the crash: %v", err)
	}
}

type diagFailure struct{ kind, model string }

func failuresOf(b *bridge) []diagFailure {
	var out []diagFailure
	for _, f := range b.Failures() {
		out = append(out, diagFailure{string(f.Kind), f.Model})
	}
	return out
}

// TestModeArguments checks the arguments sd-server gets in each GPU mode,
// before the user's own so those can override them.
func TestModeArguments(t *testing.T) {
	for mode, want := range map[tui.GPUMode]string{
		tui.ModeSafe: "--vae-tiling --backend vae=cpu",
		tui.ModeCPU:  "--backend cpu --vae-tiling",
	} {
		dir := t.TempDir()
		argsFile := filepath.Join(dir, "args")
		stub := filepath.Join(dir, "sd-server")
		os.WriteFile(stub, []byte("#!/bin/sh\necho \"$@\" > '"+argsFile+"'\nexec sleep 30\n"), 0o755)

		b := testBridge(t)
		b.base.sdServerBin = stub
		b.base.sdURL = "http://127.0.0.1:" + strconv.Itoa(freePort(t))
		b.base.sdArgs = []string{"--vae-tile-size", "128x128"}
		b.SetMode(mode)
		if err := b.Use(tui.Choice{ModelPath: "/models/m.gguf"}); err != nil {
			t.Fatal(err)
		}
		var args string
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if data, err := os.ReadFile(argsFile); err == nil && len(data) > 0 {
				args = strings.TrimSpace(string(data))
				break
			}
		}
		at, user := strings.Index(args, want), strings.Index(args, "--vae-tile-size 128x128")
		if at < 0 || user < at {
			t.Fatalf("%s: args %q, want %q before the user's", mode, args, want)
		}
		if st := b.Status(); st.Mode != mode {
			t.Fatalf("%s: status %+v", mode, st)
		}
		b.Close()
	}
}

// TestIntegratedGPUFromListDevices uses a stub sd-server that prints the
// device lines of a laptop with a built-in and a dedicated GPU.
func TestIntegratedGPUFromListDevices(t *testing.T) {
	stub := filepath.Join(t.TempDir(), "sd-server")
	os.WriteFile(stub, []byte(`#!/bin/sh
echo 'ggml_vulkan: 0 = AMD Radeon RX 6800S (AMD proprietary driver) | uma: 0 | rebar: 1'
echo 'ggml_vulkan: 1 = AMD Radeon(TM) Graphics (AMD proprietary driver) | uma: 1 | rebar: 1'
`), 0o755)
	dev, err := integratedGPU(stub)
	if err != nil || dev.Backend != "vulkan1" || dev.Name != "AMD Radeon(TM) Graphics" {
		t.Fatalf("device %+v, %v", dev, err)
	}

	none := filepath.Join(t.TempDir(), "sd-server")
	os.WriteFile(none, []byte("#!/bin/sh\necho 'MTL0\tApple M3'\n"), 0o755)
	if _, err := integratedGPU(none); !errors.Is(err, errNoIntegratedGPU) {
		t.Fatalf("no integrated GPU: %v", err)
	}
}

func TestImageCopiesAreOwnerOnly(t *testing.T) {
	b := testBridge(t)
	b.keepImage("r1", image.NewRGBA(image.Rect(0, 0, 8, 8)), nil, 42)
	files, _ := filepath.Glob(filepath.Join(b.outputsDir, "images", "*", "*.png"))
	if len(files) != 1 {
		t.Fatalf("files %v", files)
	}
	for _, p := range []string{files[0], filepath.Dir(files[0]), filepath.Join(b.outputsDir, "images")} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s is %v, want owner only", p, fi.Mode().Perm())
		}
	}
}

func TestFailedImageCopyIsRecorded(t *testing.T) {
	b := testBridge(t)
	os.WriteFile(filepath.Join(b.outputsDir, "images"), []byte("a file, not a folder"), 0o644)
	b.keepImage("r7", image.NewRGBA(image.Rect(0, 0, 8, 8)), nil, 1)
	f := b.Failures()
	if len(f) != 1 || f[0].Kind != diag.KindSave || !strings.Contains(f[0].Error, "r7") || len(f[0].Output) != 0 {
		t.Fatalf("failures %+v", f)
	}
}

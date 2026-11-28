package main

import (
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/olecve/dreambridge/internal/diag"
	"github.com/olecve/dreambridge/internal/tui"
)

func baseConfig() config {
	return config{engine: "fake", modelSize: 512, steps: 20, cfg: 7, set: map[string]bool{}}
}

func TestFinishConfigModelSelectsSDServer(t *testing.T) {
	c := baseConfig()
	c.model = "/models/My-Model_v2.safetensors"
	c.sdServerBin = "/bin/sd-server"
	if err := finishConfig(&c); err != nil {
		t.Fatal(err)
	}
	if c.engine != "sdserver" || c.modelID != "My-Model_v2" || c.modelName != "My-Model_v2" {
		t.Fatalf("config = %+v", c)
	}
	if c.host != "" {
		t.Fatalf("host = %q, want all interfaces", c.host)
	}
}

func TestFinishConfigSDXSDefaults(t *testing.T) {
	c := baseConfig()
	c.model, c.sdServerBin = "sdxs-512-q8.gguf", "x"
	finishConfig(&c)
	if c.steps != 1 || c.cfg != 1 {
		t.Fatalf("steps %d cfg %g, want 1 and 1", c.steps, c.cfg)
	}

	c = baseConfig()
	c.model, c.sdServerBin, c.steps = "sdxs.gguf", "x", 4
	c.set["default-steps"] = true
	finishConfig(&c)
	if c.steps != 4 || c.cfg != 1 {
		t.Fatalf("explicit steps overridden: steps %d cfg %g", c.steps, c.cfg)
	}
}

func TestFinishConfigSDXL(t *testing.T) {
	for name, want := range map[string]bool{
		"juggernaut-sdxl.safetensors":           true,
		"sd_xl_base_1.0.safetensors":            true,
		"cyberrealisticXL_v10.safetensors":      true,
		"sdxs-512-q8.gguf":                      false,
		"CyberRealistic_FINAL_FP16.safetensors": false,
	} {
		c := baseConfig()
		c.model, c.sdServerBin = name, "x"
		finishConfig(&c)
		if c.isSDXL != want || (want && c.modelSize != 1024) {
			t.Errorf("%s: sdxl %v size %d, want sdxl %v", name, c.isSDXL, c.modelSize, want)
		}
	}
}

func TestFinishConfigLocalOnly(t *testing.T) {
	c := baseConfig()
	c.localOnly = true
	finishConfig(&c)
	if c.host != "127.0.0.1" || c.modelID != "fake" {
		t.Fatalf("host %q id %q", c.host, c.modelID)
	}
}

func TestFinishConfigErrors(t *testing.T) {
	c := baseConfig()
	c.engine = "nope"
	if err := finishConfig(&c); err == nil {
		t.Fatal("expected unknown engine error")
	}

	// -model with no sd-server anywhere: run from an empty directory.
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	os.Chdir(t.TempDir())
	c = baseConfig()
	c.model = "m.gguf"
	if err := finishConfig(&c); err == nil {
		t.Fatalf("expected sd-server not found error, found %q", c.sdServerBin)
	}
}

func TestFindSDServerInSdcppFolder(t *testing.T) {
	dir := t.TempDir()
	name := "sd-server"
	if filepath.Separator == '\\' {
		name += ".exe"
	}
	os.MkdirAll(filepath.Join(dir, "sdcpp"), 0o755)
	os.WriteFile(filepath.Join(dir, "sdcpp", name), []byte("x"), 0o755)
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	os.Chdir(dir)
	got := findSDServer()
	want, _ := filepath.EvalSymlinks(filepath.Join(dir, "sdcpp", name))
	if gotReal, _ := filepath.EvalSymlinks(got); gotReal != want {
		t.Fatalf("findSDServer = %q, want %q", got, want)
	}
}

func TestPruneLogsKeepsNewest(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		"dreambridge-20261101-100000.log", "dreambridge-20261102-100000.log",
		"dreambridge-20261103-100000.log", "dreambridge-20261104-100000.log", "other.txt",
	} {
		os.WriteFile(filepath.Join(dir, name), nil, 0o644)
	}
	pruneLogs(dir, 2)
	left, _ := filepath.Glob(filepath.Join(dir, "*"))
	var names []string
	for _, p := range left {
		names = append(names, filepath.Base(p))
	}
	want := "dreambridge-20261103-100000.log dreambridge-20261104-100000.log other.txt"
	if strings.Join(names, " ") != want {
		t.Fatalf("left %v, want %s", names, want)
	}
}

func TestPreviousLog(t *testing.T) {
	testLogDir = t.TempDir()
	defer func() { testLogDir = "" }()
	for _, n := range []string{"dreambridge-20261128-152450.log", "dreambridge-20261128-153039.log"} {
		os.WriteFile(filepath.Join(testLogDir, n), []byte("x"), 0o644)
	}
	current := filepath.Join(testLogDir, "dreambridge-20261128-153039.log")
	if got := filepath.Base(previousLog(current)); got != "dreambridge-20261128-152450.log" {
		t.Fatalf("previous log = %s", got)
	}
}

func TestChooseLogDir(t *testing.T) {
	app := t.TempDir()
	if got := chooseLogDir(app, "/fallback"); got != filepath.Join(app, "logs") {
		t.Fatalf("writable app folder: %s", got)
	}
	if got := chooseLogDir("", "/fallback"); got != "/fallback" {
		t.Fatalf("no app folder: %s", got)
	}
	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		ro := t.TempDir()
		os.Chmod(ro, 0o555)
		defer os.Chmod(ro, 0o755)
		if got := chooseLogDir(ro, "/fallback"); got != "/fallback" {
			t.Fatalf("read-only app folder: %s", got)
		}
	}
}

func TestModeFlagsTakeNoValue(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want tui.GPUMode
	}{
		{[]string{"-igpu"}, tui.ModeIGPU},
		{[]string{"-safe", "-model", "m.gguf"}, tui.ModeSafe},
		{[]string{"-cpu-only", "-model", "m.gguf"}, tui.ModeCPU},
		{[]string{"-igpu=false"}, tui.ModeNormal},
	} {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		mode := tui.ModeNormal
		addModeFlags(fs, &mode)
		model := fs.String("model", "", "")
		if err := fs.Parse(tc.args); err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		if mode != tc.want {
			t.Errorf("%v: mode %q, want %q", tc.args, mode, tc.want)
		}
		if len(tc.args) == 3 && *model != "m.gguf" {
			t.Errorf("%v: model %q", tc.args, *model)
		}
	}
}

func TestOpenLogFileSameSecond(t *testing.T) {
	testLogDir = t.TempDir()
	defer func() { testLogDir = "" }()
	now := time.Date(2026, 11, 28, 15, 0, 0, 0, time.Local)
	var paths []string
	for i := 0; i < 3; i++ {
		f, path, err := openLogFile(now)
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
		paths = append(paths, filepath.Base(path))
	}
	if strings.Join(paths, " ") != "dreambridge-20261128-150000.log dreambridge-20261128-150000-2.log dreambridge-20261128-150000-3.log" {
		t.Fatalf("paths %v", paths)
	}
	if prev := previousLog(filepath.Join(testLogDir, "dreambridge-20261128-150000-3.log")); filepath.Base(prev) != "dreambridge-20261128-150000-2.log" {
		t.Fatalf("previous %q", prev)
	}
}

func TestOpenLogFileAfterPruning(t *testing.T) {
	testLogDir = t.TempDir()
	defer func() { testLogDir = "" }()
	now := time.Date(2026, 11, 28, 15, 0, 0, 0, time.Local)
	// More starts in one second than logs are kept: the oldest names are
	// pruned, and a new log must not reuse them.
	var last string
	for i := 0; i < keepLogs+3; i++ {
		f, path, err := openLogFile(now)
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
		last = path
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("start %d: its own log was pruned: %v", i+1, err)
		}
	}
	if logs := diag.RunLogs(testLogDir); logs[len(logs)-1] != last {
		t.Fatalf("newest %q, want %q", logs[len(logs)-1], last)
	}
}

func TestSaveImagesFlagKeepsThePicker(t *testing.T) {
	c := baseConfig()
	if choosesModel(c) {
		t.Fatal("no flags should open the picker")
	}
	c.set["save-images"] = true
	if choosesModel(c) {
		t.Fatal("-save-images=false should still open the picker")
	}
	c.set["model"] = true
	if !choosesModel(c) {
		t.Fatal("-model chooses the model")
	}
}

func TestLightningModelsGetFewSteps(t *testing.T) {
	c := withModel(baseConfig(), tui.Choice{ModelPath: "/models/DreamShaperXL_Lightning-SFW.safetensors"})
	if c.steps != 6 || c.cfg != 2 || !c.isSDXL || c.modelSize != 1024 {
		t.Fatalf("config %+v", c)
	}
	c = withModel(baseConfig(), tui.Choice{ModelPath: "/models/PixelartSpritesheet_V.1.ckpt"})
	if c.steps != defaultSteps || c.isSDXL {
		t.Fatalf("a pixel art model is not SDXL or Lightning: %+v", c)
	}
}

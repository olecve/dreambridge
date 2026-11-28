package diag

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeLog(t *testing.T, dir, name string, lines ...string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
	return p
}

const started = `time=00:00:00 level=INFO msg="dreambridge started" version=v0.0.6`

func TestAnalyzeLogs(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "dreambridge-20261128-140000.log",
		started,
		`time=14:00:01 level=INFO msg="model in use" engine=sdserver model=C:\m\sd15.safetensors mode=igpu`,
		`time=14:00:10 level=INFO msg=generate id=r1 steps=20`,
		`time=14:00:10 level=INFO msg="generation started" id=r1 queue_ms=0`,
		`time=14:00:40 level=INFO msg="generation done" id=r1 total_ms=30000`,
		`time=14:01:00 level=INFO msg="dreambridge stopped"`)
	writeLog(t, dir, "dreambridge-20261128-150000.log",
		started,
		`time=15:00:01 level=INFO msg="model in use" engine=sdserver model=C:\m\sd15.safetensors mode=normal`,
		`time=15:00:05 level=INFO msg=monitor cpu=20% memory=10.0/31.2GB power=battery,40% gpu0="AMD Radeon RX 6800S 99% 7.9/8.0GB 88C 95W"`,
		`time=15:00:06 level=INFO msg=generate id=r1 steps=20`,
		`time=15:00:06 level=INFO msg="generation started" id=r1 queue_ms=0`)
	writeLog(t, dir, "dreambridge-20261128-152450.log",
		started,
		`time=15:24:51 level=INFO msg="model in use" engine=sdserver model=C:\m\sd15.safetensors mode=normal`,
		`time=15:25:00 level=INFO msg=generate id=r1 steps=20`,
		`time=15:25:00 level=INFO msg="generation started" id=r1 queue_ms=0`,
		`time=15:25:01 level=INFO msg=generate id=r2 steps=20`,
		`time=15:25:03 level=INFO msg="generation progress" id=r1 step=5 total=20`,
		`time=15:25:04 level=INFO msg=monitor cpu=30% memory=12.0/31.2GB power=AC,80% gpu0="AMD Radeon RX 6800S 98% 6.0/8.0GB 80C 92W"`,
		`ggml_vulkan: some sd-server output`)
	current := writeLog(t, dir, "dreambridge-20261128-153039.log", `time=15:30:39 level=INFO msg=listening addr=:8081`)

	a := analyze(dir, current)
	if len(a.Runs) != 4 || !a.Runs[0].Current || a.Runs[3].Clean != true {
		t.Fatalf("runs %+v", a.Runs)
	}
	newest := a.Runs[1]
	if newest.Clean || !newest.InGeneration || newest.LastStep != "step 5 of 20" || newest.Mode != "normal" || newest.Model != "sd15.safetensors" {
		t.Fatalf("crashed run %+v", newest)
	}
	text := a.Text()
	for _, want := range []string{
		"PROBLEM: The run of Nov 28 15:24 (sd15.safetensors, normal mode) ended abruptly during a generation, at step 5 of 20.",
		"PROBLEM: 2 of the last 3 runs ended abruptly. All of them ran a model on the dedicated GPU",
		"stopped inside a generation (step 5 of 20)",
		"ended cleanly",
		"running now",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if a.Findings[0].Severity != SevProblem {
		t.Errorf("the most serious finding must come first: %+v", a.Findings[0])
	}
}

func TestMonitorFindings(t *testing.T) {
	fs := monitorFindings(`cpu=20% memory=30.0/31.2GB power=battery,40% gpu0="AMD Radeon RX 6800S 99% 7.9/8.0GB 88C 95W"`, "before that crash")
	var text []string
	for _, f := range fs {
		text = append(text, f.Text)
	}
	all := strings.Join(text, "\n")
	for _, want := range []string{"GPU was hot before that crash", "GPU's memory was nearly full", "computer's memory was nearly full", "ran on battery"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in:\n%s", want, all)
		}
	}
	if len(monitorFindings(`cpu=5% memory=8.0/31.2GB power=AC,100% gpu0="X 10% 1.0/8.0GB 50C 20W"`, "now")) != 0 {
		t.Error("calm readings gave findings")
	}
}

func TestAnalyzeLogsErrorsOnceAndSection(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "dreambridge-20261128-140000.log",
		started,
		`time=14:00:10 level=INFO msg=generate id=r1 steps=20`,
		`time=14:00:10 level=INFO msg="generation started" id=r1 queue_ms=0`,
		`time=14:00:12 level=ERROR msg=failure kind=generate err="sd-server: out of memory" hint=x`,
		`time=14:00:12 level=WARN msg="generation failed" id=r1 err="sd-server: out of memory"`,
		`time=14:00:13 level=ERROR msg=failure kind=start err="exit status 1" hint=x`,
		`time=14:01:00 level=INFO msg="dreambridge stopped"`)
	a := analyze(dir, "")
	if r := a.Runs[0]; !r.Clean || r.Failed != 1 || len(r.Errors) != 2 {
		t.Fatalf("run %+v", r)
	}
	if len(a.Findings) != 2 || a.Findings[0].Text != "Error: sd-server: out of memory" || a.Findings[0].Hint == "" {
		t.Fatalf("findings %+v", a.Findings)
	}
	s := a.Section()
	if s.Title != "Log analysis" || !strings.HasPrefix(s.Lines[0], "warning: Error: sd-server: out of memory") {
		t.Fatalf("section %+v", s)
	}
}

func TestAnalyzeNoLogs(t *testing.T) {
	a := analyze(t.TempDir(), "")
	if len(a.Runs) != 0 || !strings.Contains(a.Text(), "Nothing suspicious found.") {
		t.Fatalf("%+v", a)
	}
}

func TestAnalyzeQueuedRequests(t *testing.T) {
	dir := t.TempDir()
	// r2 queues behind r1. r1 finishes, r2 starts and the log ends at its
	// first step. r3 gave up in the queue and never started.
	writeLog(t, dir, "dreambridge-20261128-140000.log",
		started,
		`time=14:00:10 level=INFO msg=generate id=r1`,
		`time=14:00:10 level=INFO msg="generation started" id=r1`,
		`time=14:00:11 level=INFO msg=generate id=r2`,
		`time=14:00:11 level=INFO msg=generate id=r3`,
		`time=14:00:12 level=INFO msg="generation progress" id=r1 step=10 total=20`,
		`time=14:00:20 level=INFO msg="generation done" id=r1`,
		`time=14:00:20 level=INFO msg="generation started" id=r2`)
	r := analyze(dir, "").Runs[0]
	if !r.InGeneration || r.LastStep != "" || r.Done != 1 {
		t.Fatalf("run %+v", r)
	}
	writeLog(t, dir, "dreambridge-20261128-150000.log",
		started,
		`time=15:00:10 level=INFO msg=generate id=r1`,
		`time=15:00:11 level=INFO msg=generate id=r2`,
		`time=15:00:12 level=INFO msg="generation started" id=r1`,
		`time=15:00:13 level=INFO msg="generation done" id=r1`)
	if r := analyze(dir, "").Runs[0]; r.InGeneration {
		t.Fatalf("a request that never left the queue counts as running: %+v", r)
	}
}

func TestOlderLogsHaveUnknownEnds(t *testing.T) {
	dir := t.TempDir()
	// v0.0.5 logs: a normal quit from the terminal UI logged no end.
	for _, name := range []string{"dreambridge-20261127-100000.log", "dreambridge-20261127-110000.log"} {
		writeLog(t, dir, name,
			`time=10:00:01 level=INFO msg="model in use" engine=sdserver model=m.gguf mode=normal`,
			`time=10:00:02 level=INFO msg=generate id=r1`)
	}
	writeLog(t, dir, "dreambridge-20261127-120000.log", `time=12:00:01 level=INFO msg="shutting down"`)
	a := analyze(dir, "")
	for _, f := range a.Findings {
		if f.Severity == SevProblem {
			t.Errorf("older logs reported as crashes: %+v", f)
		}
	}
	if r := a.Runs[1]; r.EndKnown || !strings.Contains(r.Line(), "end unknown") {
		t.Errorf("run %+v: %s", r, r.Line())
	}
	if r := a.Runs[0]; !r.EndKnown || !r.Clean {
		t.Errorf("a logged shutdown is known: %+v", r)
	}
}

func TestGPUPatternNeedsModelRuns(t *testing.T) {
	dir := t.TempDir()
	// Two abrupt ends without a model on sd-server (fake engine, killed
	// before a model loaded), and one clean CPU-only run.
	writeLog(t, dir, "dreambridge-20261128-100000.log", started,
		`time=10:00:01 level=INFO msg="model in use" engine=fake model="" mode=normal`)
	writeLog(t, dir, "dreambridge-20261128-110000.log", started)
	writeLog(t, dir, "dreambridge-20261128-120000.log", started,
		`time=12:00:01 level=INFO msg="model in use" engine=sdserver model=m.gguf mode=cpu`,
		`time=12:00:09 level=INFO msg="dreambridge stopped"`)
	for _, f := range analyze(dir, "").Findings {
		if strings.Contains(f.Text, "dedicated GPU") {
			t.Fatalf("GPU pattern without GPU runs: %+v", f)
		}
	}
}

func TestRunLogsOrder(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"dreambridge-20261128-150000-2.log", "dreambridge-20261128-150000.log",
		"dreambridge-20261128-150000-10.log", "dreambridge-20261128-140000.log", "dreambridge-20261128-150001.log"} {
		writeLog(t, dir, n)
	}
	var got []string
	for _, f := range RunLogs(dir) {
		got = append(got, filepath.Base(f))
	}
	want := "dreambridge-20261128-140000.log dreambridge-20261128-150000.log dreambridge-20261128-150000-2.log dreambridge-20261128-150000-10.log dreambridge-20261128-150001.log"
	if strings.Join(got, " ") != want {
		t.Fatalf("order %v", got)
	}
	if r := analyze(dir, "").Runs[1]; filepath.Base(r.Path) != "dreambridge-20261128-150000-10.log" || r.Started.Format("15:04:05") != "15:00:00" {
		t.Fatalf("newest of the same second: %+v", r)
	}
}

func TestGPUPatternUsesLoggedBackend(t *testing.T) {
	dir := t.TempDir()
	// Two crashes: an external sd-server without a local model, and a
	// model on the CPU through the user's own --backend. One clean run on
	// the integrated GPU. None of this blames the dedicated GPU.
	writeLog(t, dir, "dreambridge-20261128-100000.log", started,
		`time=10:00:01 level=INFO msg="model in use" engine=sdserver model="" mode=normal gpu=none`)
	writeLog(t, dir, "dreambridge-20261128-110000.log", started,
		`time=11:00:01 level=INFO msg="model in use" engine=sdserver model=m.gguf mode=normal gpu=custom`)
	writeLog(t, dir, "dreambridge-20261128-120000.log", started,
		`time=12:00:01 level=INFO msg="model in use" engine=sdserver model=m.gguf mode=igpu gpu=integrated`,
		`time=12:00:09 level=INFO msg="dreambridge stopped"`)
	a := analyze(dir, "")
	for _, f := range a.Findings {
		if strings.Contains(f.Text, "dedicated GPU") {
			t.Fatalf("GPU pattern from runs that did not use it: %+v", f)
		}
	}
	if !strings.Contains(a.Runs[2].Line(), "no model") {
		t.Errorf("external sd-server run: %s", a.Runs[2].Line())
	}
	// The same crashes with gpu=default do form the pattern.
	for _, n := range []string{"dreambridge-20261128-100000.log", "dreambridge-20261128-110000.log"} {
		writeLog(t, dir, n, started, `time=10:00:01 level=INFO msg="model in use" engine=sdserver model=m.gguf mode=safe gpu=default`)
	}
	if f := analyze(dir, "").Findings; !strings.Contains(fmt.Sprint(f), "ran a model on the dedicated GPU") {
		t.Fatalf("no pattern: %+v", f)
	}
}

func TestShuttingDownIsNotAnEndInNewLogs(t *testing.T) {
	dir := t.TempDir()
	// Killed while stopping sd-server, after "shutting down".
	writeLog(t, dir, "dreambridge-20261128-100000.log", started,
		`time=10:00:01 level=INFO msg="shutting down"`)
	if r := analyze(dir, "").Runs[0]; r.Clean || !r.EndKnown {
		t.Fatalf("run %+v", r)
	}
}

func TestLoggedHintsAreKept(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "dreambridge-20261128-100000.log", started,
		`time=10:00:01 level=INFO msg="generation started" id=r1`,
		// The order the bridge logs them in: the failure, then the end.
		`time=10:00:02 level=ERROR msg=failure kind=generate err="sd-server: HTTP 500" hint="The GPU driver reset (device lost)."`,
		`time=10:00:02 level=WARN msg="generation failed" id=r1 err="sd-server: HTTP 500"`,
		`time=10:00:03 level=ERROR msg=failure kind=crash err="exit status 1" hint="Out of GPU memory."`,
		`time=10:00:09 level=INFO msg="dreambridge stopped"`)
	got := map[string]string{}
	for _, f := range analyze(dir, "").Findings {
		got[f.Text] = f.Hint
	}
	if got["Error: sd-server: HTTP 500"] != "The GPU driver reset (device lost)." || got["Error: crash: exit status 1"] != "Out of GPU memory." {
		t.Fatalf("findings %+v", got)
	}
}

func TestGPUPatternIgnoresCustomBackends(t *testing.T) {
	dir := t.TempDir()
	model := func(gpu string) string {
		return `time=10:00:01 level=INFO msg="model in use" engine=sdserver model=m.gguf mode=normal gpu=` + gpu
	}
	writeLog(t, dir, "dreambridge-20261128-100000.log", started, model("default"))
	writeLog(t, dir, "dreambridge-20261128-110000.log", started, model("default"))
	writeLog(t, dir, "dreambridge-20261128-120000.log", started, model("custom"))
	writeLog(t, dir, "dreambridge-20261128-130000.log", started, model("cpu"), `time=13:00:09 level=INFO msg="dreambridge stopped"`)
	f := fmt.Sprint(analyze(dir, "").Findings)
	if !strings.Contains(f, "3 of the last 4 runs ended abruptly. The 2 of them with a known backend all ran a model on the dedicated GPU") {
		t.Fatalf("findings %s", f)
	}
}

func TestRepeatedErrorKeepsLoggedHint(t *testing.T) {
	dir := t.TempDir()
	writeLog(t, dir, "dreambridge-20261128-100000.log", started,
		`time=10:00:02 level=WARN msg="generation failed" id=r1 err="sd-server: HTTP 500"`,
		`time=10:00:05 level=ERROR msg=failure kind=generate err="sd-server: HTTP 500" hint="The GPU driver reset (device lost)."`,
		`time=10:00:05 level=WARN msg="generation failed" id=r2 err="sd-server: HTTP 500"`,
		`time=10:00:09 level=INFO msg="dreambridge stopped"`)
	fs := analyze(dir, "").Findings
	if len(fs) != 1 || fs[0].Hint != "The GPU driver reset (device lost)." {
		t.Fatalf("findings %+v", fs)
	}
}

// analyze is AnalyzeLogs without the host's Windows event log, so the
// tests give the same result on every machine.
func analyze(dir, current string) Analysis {
	return AnalyzeLogsWith(dir, current, nil, time.Now())
}

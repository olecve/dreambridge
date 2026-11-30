package tui

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/olecve/dreambridge/internal/diag"
	dl "github.com/olecve/dreambridge/internal/download"
	"github.com/olecve/dreambridge/internal/modelinfo"
	"github.com/olecve/dreambridge/internal/selftest"
	"github.com/olecve/dreambridge/internal/sysstat"

	"github.com/olecve/dreambridge/internal/server"
)

// fakeBackend records what the UI asks for.
type fakeBackend struct {
	mu      sync.Mutex
	used    []Choice
	useErr  error
	health  error
	tests   int
	testRes selftest.Result
	testErr error
	fails   []diag.Failure

	reportSections []diag.Section

	mode        GPUMode
	restarts    int
	engine      string // "" means sd-server
	pid         int
	igpu        string // integrated GPU name, "" for none
	detects     int    // DetectIGPU calls
	pending     bool   // still looking for the integrated GPU
	loras       []LoRA
	resets      int
	resetErr    error
	loraResults map[string]LoRAResult
	loraDir     string // the running sd-server's LoRA folder
	family      modelinfo.Family
	familySure  modelinfo.Family
}

func (b *fakeBackend) Use(c Choice) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.used = append(b.used, c)
	return b.useErr
}
func (b *fakeBackend) Health(context.Context) error { return b.health }
func (b *fakeBackend) SelfTest(context.Context) (selftest.Result, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tests++
	return b.testRes, b.testErr
}
func (b *fakeBackend) Failures() []diag.Failure {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]diag.Failure(nil), b.fails...)
}
func (b *fakeBackend) RecordFailure(k diag.Kind, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fails = append(b.fails, diag.Failure{Kind: k, Error: err.Error(), Hint: diag.Explain(err.Error(), nil)})
}
func (b *fakeBackend) Report(_ context.Context, extra []diag.Section) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.reportSections = extra
	return "/out/dreambridge-report.txt", nil
}
func (b *fakeBackend) LoRAs() []LoRA {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]LoRA(nil), b.loras...)
}

func (b *fakeBackend) SetLoRAs(l []LoRA) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loras = append([]LoRA(nil), l...)
}

func (b *fakeBackend) ResetSettings() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.mode, b.loras, b.resets = ModeNormal, nil, b.resets+1
	return b.resetErr
}

func (b *fakeBackend) DetectIGPU() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.detects++
}

func (b *fakeBackend) SetMode(m GPUMode) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.mode = m
}
func (b *fakeBackend) Restart() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.restarts++
	return nil
}
func (b *fakeBackend) Status() Status {
	b.mu.Lock()
	mode, engine, pid := b.mode, b.engine, b.pid
	b.mu.Unlock()
	if mode == "" {
		mode = ModeNormal
	}
	if engine == "" {
		engine = "sd-server"
	}
	return Status{Engine: engine, PID: pid, Mode: mode, ModeNext: mode, IGPU: b.igpu, IGPUPending: b.pending, LoRADir: b.loraDir, ModelFamily: b.family, ModelFamilySure: b.familySure, LoRAResults: b.loraResults, Model: "m.gguf", ControlPort: 8808, GenPort: 8081,
		Addrs: []string{"192.168.1.20"}, OutputsDir: "/out", LogPath: "/log/dreambridge.log"}
}

func testOptions(t *testing.T, b *fakeBackend) Options {
	models := t.TempDir()
	os.WriteFile(filepath.Join(models, "local-model.gguf"), []byte("x"), 0o644)
	return Options{
		Backend: b, State: NewState(), Version: "v-test",
		SDServer: "/bin/sd-server", ModelDirs: []string{models}, DownloadDir: models,
		Download: func(context.Context, string, string, func(int64, int64)) (string, error) {
			return "", errors.New("no download in this test")
		},
	}
}

// send applies messages and returns the updated model.
func send(m tea.Model, msgs ...tea.Msg) model {
	for _, msg := range msgs {
		m, _ = m.Update(msg)
	}
	return m.(model)
}

func key(s string) tea.KeyPressMsg {
	switch s {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	}
	return tea.KeyPressMsg{Code: rune(s[0]), Text: s}
}

// run executes a command and feeds its message back, like the program does.
func run(t *testing.T, m model, cmd tea.Cmd) model {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected a command")
	}
	return send(m, cmd())
}

// screenText is the visible screen with runs of spaces collapsed, so tests
// can match "esc back" whatever the padding.
func screenText(m model) string {
	lines := strings.Split(visible(m.View().Content), "\n")
	for i, l := range lines {
		lines[i] = strings.Join(strings.Fields(l), " ")
	}
	return strings.Join(lines, "\n")
}

var size = tea.WindowSizeMsg{Width: 120, Height: 40}

func TestPickerListsModelsDownloadsAndFake(t *testing.T) {
	m := send(newModel(testOptions(t, &fakeBackend{})), size)
	text := screenText(m)
	for _, want := range []string{"Choose a model", "local-model.gguf", "⬇ Get models, LoRAs and upscalers…", "Open a model file…", "Fake engine", "enter choose"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Paste a link") || strings.Contains(text, Catalog[0].Name) {
		t.Errorf("downloads belong in the Get list, not the main one:\n%s", text)
	}
	if m.items[m.cursor].kind != itemLocal {
		t.Fatalf("cursor should start on the local model, is on %v", m.items[m.cursor].kind)
	}
	m = openGet(t, m)
	text = screenText(m)
	for _, want := range []string{"⬇ " + Catalog[0].Name, "⬇ Paste a link"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in the Get list:\n%s", want, text)
		}
	}
	if m = send(m, key("esc")); m.getView {
		t.Fatal("esc goes back to the models")
	}
}

// openGet opens the picker's "Get" list, as choosing "Get models…" does.
func openGet(t *testing.T, m model) model {
	t.Helper()
	for i, it := range m.items {
		if it.kind == itemGet {
			m.cursor = i
			m = send(m, key("enter"))
			if !strings.Contains(screenText(m), "Get models, LoRAs and upscalers") {
				t.Fatalf("the Get list should say what it is:\n%s", screenText(m))
			}
			return m
		}
	}
	t.Fatal("no Get row in the picker")
	return m
}

func TestPickerStartsLocalModel(t *testing.T) {
	b := &fakeBackend{}
	m := send(newModel(testOptions(t, b)), size)
	next, cmd := m.Update(key("enter"))
	m = run(t, next.(model), cmd)
	if len(b.used) != 1 || filepath.Base(b.used[0].ModelPath) != "local-model.gguf" {
		t.Fatalf("used %+v", b.used)
	}
	if m.screen != screenRun || m.starting {
		t.Fatalf("screen %v starting %v", m.screen, m.starting)
	}
	text := screenText(send(m, tickMsg{}))
	for _, want := range []string{"192.168.1.20", "control :8808", "generation :8081", "t test image", "m change model"} {
		if !strings.Contains(text, want) {
			t.Errorf("dashboard missing %q:\n%s", want, text)
		}
	}
}

func TestPickerFakeEngineAndBack(t *testing.T) {
	b := &fakeBackend{}
	m := send(newModel(testOptions(t, b)), size)
	m = send(m, key("up")) // wraps to the last item: the fake engine
	if m.items[m.cursor].kind != itemFake {
		t.Fatalf("cursor on %v", m.items[m.cursor].kind)
	}
	next, cmd := m.Update(key("enter"))
	m = run(t, next.(model), cmd)
	if !b.used[0].Fake {
		t.Fatalf("used %+v", b.used)
	}
	// m opens the picker again; esc returns to the dashboard.
	m = send(m, key("m"))
	if m.screen != screenPicker || !strings.Contains(screenText(m), "esc back") {
		t.Fatalf("picker not shown with back: %v", m.screen)
	}
	if m = send(m, key("esc")); m.screen != screenRun {
		t.Fatal("esc did not return to the dashboard")
	}
}

func TestPasteLinkStartsDownload(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	var gotURL, gotName string
	opt.Download = func(_ context.Context, rawURL, fileName string, progress func(int64, int64)) (string, error) {
		gotURL, gotName = rawURL, fileName
		progress(50, 100)
		path := filepath.Join(opt.DownloadDir, "pasted.safetensors")
		return path, os.WriteFile(path, []byte("x"), 0o644)
	}
	m := send(newModel(opt), size)
	m = openGet(t, m)
	for i, it := range m.items {
		if it.kind == itemLink {
			m.cursor = i
		}
	}
	m = send(m, key("enter"), tea.PasteMsg{Content: "https://example.com/pasted.safetensors\n"})
	if !strings.Contains(screenText(m), "https://example.com/pasted.safetensors") {
		t.Fatalf("pasted text not shown:\n%s", screenText(m))
	}
	next, cmd := m.Update(key("enter"))
	m = next.(model)
	// Feed download events until it is done.
	for m.dl != nil {
		next, cmd = m.Update(cmd())
		m = next.(model)
	}
	if gotURL != "https://example.com/pasted.safetensors" || gotName != "" {
		t.Fatalf("download got %q %q", gotURL, gotName)
	}
	if it := m.items[m.cursor]; filepath.Base(it.path) != "pasted.safetensors" || !strings.Contains(m.note, "Saved") {
		t.Fatalf("downloaded model not selected: %+v, note %q", it, m.note)
	}
}

func TestCatalogDownloadErrorIsShown(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.Download = func(context.Context, string, string, func(int64, int64)) (string, error) {
		return "", errors.New("HTTP 404")
	}
	m := send(newModel(opt), size)
	m = openGet(t, m)
	for i, it := range m.items {
		if it.kind == itemCatalog {
			m.cursor = i
			break
		}
	}
	next, cmd := m.Update(key("enter"))
	m = run(t, next.(model), cmd)
	if m.dl != nil || !strings.Contains(screenText(m), "Download failed: HTTP 404") {
		t.Fatalf("error not shown:\n%s", screenText(m))
	}
}

func TestTypedPathInput(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	file := filepath.Join(opt.ModelDirs[0], "local-model.gguf")
	m := send(newModel(opt), size)
	for i, it := range m.items {
		if it.kind == itemPath {
			m.cursor = i
		}
	}
	m = send(m, key("enter"))
	for _, r := range "/no/such" {
		m = send(m, key(string(r)))
	}
	m = send(m, key("enter"))
	if !strings.Contains(m.note, "Not a file") {
		t.Fatalf("note %q", m.note)
	}
	m = send(m, key("enter"), tea.PasteMsg{Content: `"` + file + `"`})
	next, cmd := m.Update(key("enter"))
	run(t, next.(model), cmd)
	if len(b.used) != 1 || b.used[0].ModelPath != file {
		t.Fatalf("used %+v", b.used)
	}
}

func TestDashboardSelfTest(t *testing.T) {
	b := &fakeBackend{testRes: selftest.Result{Path: "/out/test.png", Width: 512, Height: 512, GenMs: 4200}}
	opt := testOptions(t, b)
	opt.Start = &Choice{Fake: true}
	m := send(newModel(opt), size)
	m = send(m, startedMsg{})
	next, cmd := m.Update(key("t"))
	m = next.(model)
	if !m.testing || !strings.Contains(screenText(m), "generating a test image") {
		t.Fatal("test not started")
	}
	m = run(t, m, cmd)
	if b.tests != 1 || m.testing || !strings.Contains(screenText(m), "test image saved (512x512, 4.2s): /out/test.png") {
		t.Fatalf("result not shown:\n%s", screenText(m))
	}

	b.testErr = errors.New("out of memory")
	next, cmd = m.Update(key("t"))
	m = run(t, next.(model), cmd)
	if !strings.Contains(screenText(m), "test failed: out of memory") {
		t.Fatalf("error not shown:\n%s", screenText(m))
	}
}

func TestDashboardStartFailureAndHealth(t *testing.T) {
	b := &fakeBackend{useErr: errors.New("sd-server not found"), health: errors.New("no models loaded")}
	opt := testOptions(t, b)
	opt.Start = &Choice{ModelPath: "m.gguf"}
	m := send(newModel(opt), size)
	m = run(t, m, m.use(*opt.Start))
	if !strings.Contains(screenText(m), "Failed to start: sd-server not found") || !strings.Contains(screenText(m), "● failed") {
		t.Fatalf("start error not shown:\n%s", screenText(m))
	}
	b.useErr = nil
	m = send(m, startedMsg{}, healthMsg{b.health})
	if text := screenText(m); !strings.Contains(text, "● not ready") || !strings.Contains(text, "no models loaded") {
		t.Fatalf("health not shown:\n%s", text)
	}
}

func TestDashboardShowsGenerationAndLogs(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.Start = &Choice{Fake: true}
	for i := 0; i < 100; i++ {
		opt.State.Write([]byte("log line " + string(rune('A'+i%26)) + "\n"))
	}
	opt.State.SetHealth(nil)
	opt.State.GenerateStart("a red fox", 512, 512, 20)
	opt.State.GenerateProgress(10, 20)
	opt.State.Request(server.RequestInfo{ID: "r1", RemoteIP: "10.0.0.5", Method: "POST", Path: "/generate", Status: 200, Took: time.Second})
	m := send(newModel(opt), size, startedMsg{})
	text := screenText(m)
	for _, want := range []string{"● generating", "10/20", `"a red fox"`, "10.0.0.5", "log line"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	if lines := strings.Split(m.View().Content, "\n"); len(lines) != size.Height {
		t.Fatalf("view has %d lines, want %d", len(lines), size.Height)
	}
	// Scrolling up shows the hint, End follows again.
	m = send(m, key("up"), key("up"))
	if !strings.Contains(screenText(m), "scrolled up 2 lines") {
		t.Fatalf("no scroll hint:\n%s", screenText(m))
	}
	m = send(m, tea.KeyPressMsg{Code: tea.KeyEnd})
	if m.logScroll != 0 {
		t.Fatal("End did not follow the log")
	}
	// l shows the log full screen.
	if full := screenText(send(m, key("l"))); strings.Contains(full, "Connect your web UI") {
		t.Fatal("full log still shows the dashboard")
	}
}

func TestQuitAsksFirst(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.Start = &Choice{Fake: true}
	m := send(newModel(opt), size, startedMsg{}, key("q"))
	if !m.confirmQuit || !strings.Contains(screenText(m), "Stop dreambridge and sd-server?") {
		t.Fatal("no confirmation")
	}
	if m = send(m, key("n")); m.confirmQuit {
		t.Fatal("n did not cancel")
	}
	m = send(m, key("q"))
	if _, cmd := m.Update(key("y")); cmd == nil {
		t.Fatal("y did not quit")
	}
}

func TestOpenOutputs(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.Start = &Choice{Fake: true}
	var opened string
	opt.OpenFolder = func(p string) error { opened = p; return nil }
	m := send(newModel(opt), size, startedMsg{}, tickMsg{}, key("o"))
	if opened != "/out" || !strings.Contains(screenText(m), "opened /out") {
		t.Fatalf("opened %q", opened)
	}
}

func TestNoSDServerOnlyFakeRuns(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.SDServer = ""
	m := send(newModel(opt), size)
	if !strings.Contains(screenText(m), "sd-server not found") {
		t.Fatal("no warning")
	}
	m.cursor = 0 // the local model
	m = send(m, key("enter"))
	if m.screen != screenPicker || !strings.Contains(m.note, "sd-server was not found") {
		t.Fatalf("local model should not start: screen %v note %q", m.screen, m.note)
	}
}

func TestDashboardStatsLine(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.Start = &Choice{Fake: true}
	m := send(newModel(opt), size, startedMsg{})
	if strings.Contains(screenText(m), "Memory") {
		t.Fatal("stats shown before the first reading")
	}
	m = send(m, statsMsg{sample: sysstat.Sample{
		CPU: 91, MemUsed: 6 << 30, MemTotal: 16 << 30,
		ProcOK: true, ProcCPU: 180, ProcRSS: 2 << 30,
	}})
	text := screenText(m)
	for _, want := range []string{"CPU", "91%", "Memory", "6.0 GB / 16.0 GB", "sd-server 2.0 GB · 180% CPU"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q:\n%s", want, text)
		}
	}
	m = send(m, statsMsg{err: errors.New("not supported")})
	if !strings.Contains(screenText(m), "6.0 GB / 16.0 GB") {
		t.Fatal("a failed reading should keep the last good one")
	}
}

func TestGaugeColors(t *testing.T) {
	if gauge(10, 10) != okStyle.Render(bar(10, 100, 10)) ||
		gauge(70, 10) != warnStyle.Render(bar(70, 100, 10)) ||
		gauge(95, 10) != errStyle.Render(bar(95, 100, 10)) {
		t.Fatal("gauge colors do not follow the thresholds")
	}
}

func TestDashboardShowsFailuresAndDetails(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	opt.Start = &Choice{Fake: true}
	m := send(newModel(opt), size, startedMsg{})
	if strings.Contains(screenText(send(m, key("?"))), "Failures") {
		t.Fatal("the menu offers failures without failures")
	}
	b.mu.Lock()
	b.fails = append(b.fails, diag.Failure{
		Time: time.Date(2026, 11, 28, 12, 31, 0, 0, time.Local), Kind: diag.KindCrash, Error: "sd-server exited: exit status 1",
		Model: "m.gguf", Hint: "The GPU ran out of memory.", Output: []string{"loading model", "ErrorOutOfDeviceMemory"},
	})
	b.mu.Unlock()
	text := screenText(m)
	for _, want := range []string{"⚠ 12:31:00 crash: sd-server exited: exit status 1", "→ The GPU ran out of memory."} {
		if !strings.Contains(text, want) {
			t.Errorf("dashboard missing %q:\n%s", want, text)
		}
	}
	if text := screenText(send(m, key("?"))); !strings.Contains(text, "Failures") {
		t.Errorf("the menu lacks the failures:\n%s", text)
	}
	text = screenText(send(m, key("f")))
	for _, want := range []string{"Failures", "model: m.gguf", "likely cause: The GPU ran out of memory.", "ErrorOutOfDeviceMemory"} {
		if !strings.Contains(text, want) {
			t.Errorf("failures view missing %q:\n%s", want, text)
		}
	}
	if m = send(m, key("f"), key("esc")); m.showFails {
		t.Fatal("esc did not close the failures view")
	}
}

func TestDownloadFailureIsRecorded(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	opt.Download = func(context.Context, string, string, func(int64, int64)) (string, error) {
		return "", errors.New("HTTP 401: this file needs a login")
	}
	m := send(newModel(opt), size)
	m = openGet(t, m)
	for i, it := range m.items {
		if it.kind == itemCatalog {
			m.cursor = i
			break
		}
	}
	next, cmd := m.Update(key("enter"))
	run(t, next.(model), cmd)
	if f := b.Failures(); len(f) != 1 || f[0].Kind != diag.KindDownload || !strings.Contains(f[0].Hint, "needs an account") {
		t.Fatalf("failures %+v", f)
	}
}

func TestDashboardConnectedDevices(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.Start = &Choice{Fake: true}
	m := send(newModel(opt), size, startedMsg{})
	if !strings.Contains(screenText(m), "No other device has connected yet") {
		t.Fatalf("no hint:\n%s", screenText(m))
	}
	// Local requests do not count; polling /status from the phone does.
	opt.State.Request(server.RequestInfo{Listener: "control", RemoteIP: "127.0.0.1", Path: "/info", Status: 200})
	if !strings.Contains(screenText(m), "No other device has connected yet") {
		t.Fatal("a local request counted as another device")
	}
	opt.State.Request(server.RequestInfo{Listener: "control", RemoteIP: "192.168.1.31", Path: "/status", Status: 200})
	opt.State.Request(server.RequestInfo{Listener: "generation", RemoteIP: "192.168.1.31", Path: "/generate", Status: 200})
	text := screenText(m)
	if !strings.Contains(text, "Connected devices: 192.168.1.31 (control ") || !strings.Contains(text, "generation ") {
		t.Fatalf("device not shown:\n%s", text)
	}
}

func TestDashboardShowsTimingBreakdown(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.Start = &Choice{Fake: true}
	opt.State.GenerateStart("x", 512, 512, 20)
	opt.State.GenerateDone(server.Timing{Queue: 200 * time.Millisecond, Engine: 3900 * time.Millisecond, Progress: 100 * time.Millisecond, Encode: 100 * time.Millisecond, Send: 50 * time.Millisecond, FirstStepMs: 310}, nil)
	text := screenText(send(newModel(opt), size, startedMsg{}))
	if !strings.Contains(text, "512x512, 20 steps, 4.3s (first step 310ms; queue 200ms, engine 3.9s, progress 100ms, encode 100ms, send 50ms)") {
		t.Fatalf("timing not shown:\n%s", text)
	}
}

func TestDashboardShowsSettingsWarning(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.Start = &Choice{Fake: true}
	opt.State.SettingsWarning("this is a one-step model (SDXS): use 1 step and CFG 1")
	if text := screenText(send(newModel(opt), size, startedMsg{})); !strings.Contains(text, "Note") || !strings.Contains(text, "one-step model (SDXS)") {
		t.Fatalf("warning not shown:\n%s", text)
	}
}

func TestDashboardWritesReport(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	opt.Start = &Choice{Fake: true}
	opt.State.Request(server.RequestInfo{ID: "r9", RemoteIP: "192.168.1.31", Method: "POST", Path: "/generate", Status: 200})
	m := send(newModel(opt), size, startedMsg{})
	next, cmd := m.Update(key("d"))
	m = run(t, next.(model), cmd)
	if !strings.Contains(screenText(m), "report saved (send this file when asking for help): /out/dreambridge-report.txt") {
		t.Fatalf("no notice:\n%s", screenText(m))
	}
	var titles []string
	for _, s := range b.reportSections {
		titles = append(titles, s.Title)
	}
	if strings.Join(titles, ",") != "Dashboard,Other devices,Recent requests" || len(b.reportSections[1].Lines) != 1 {
		t.Fatalf("sections %+v", b.reportSections)
	}
}

func TestStoppedDownloadIsNotAFailure(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	started := make(chan struct{})
	opt.Download = func(ctx context.Context, _, _ string, _ func(int64, int64)) (string, error) {
		close(started)
		<-ctx.Done()
		return "", ctx.Err()
	}
	m := send(newModel(opt), size)
	m = openGet(t, m)
	for i, it := range m.items {
		if it.kind == itemCatalog {
			m.cursor = i
			break
		}
	}
	next, cmd := m.Update(key("enter"))
	m = next.(model)
	<-started
	m = send(m, key("esc"))
	m = send(m, cmd())
	if len(b.Failures()) != 0 || !strings.Contains(m.note, "Download stopped") || m.noteErr {
		t.Fatalf("failures %+v, note %q (error %v)", b.Failures(), m.note, m.noteErr)
	}
}

func TestFailuresViewScrolls(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	opt.Start = &Choice{Fake: true}
	for i := 0; i < 8; i++ {
		b.fails = append(b.fails, diag.Failure{Time: time.Now(), Kind: diag.KindGenerate, Error: fmt.Sprintf("failure number %d", i),
			Output: []string{"a", "b", "c", "d", "e", "f"}})
	}
	m := send(newModel(opt), tea.WindowSizeMsg{Width: 100, Height: 24}, startedMsg{}, key("f"))
	text := screenText(m)
	if !strings.Contains(text, "failure number 7") || strings.Contains(text, "failure number 0") || !strings.Contains(text, "more lines") {
		t.Fatalf("first page:\n%s", text)
	}
	m = send(m, tea.KeyPressMsg{Code: tea.KeyEnd})
	text = screenText(m)
	if !strings.Contains(text, "failure number 0") || !strings.Contains(text, "lines above") {
		t.Fatalf("after End:\n%s", text)
	}
	if lines := strings.Split(m.View().Content, "\n"); len(lines) != 24 {
		t.Fatalf("%d lines, want 24", len(lines))
	}
	// Up after End moves the view at once, one line up from the last page.
	above := regexp.MustCompile(`↑ (\d+) lines above`)
	atEnd := above.FindStringSubmatch(screenText(m))
	afterUp := above.FindStringSubmatch(screenText(send(m, key("up"))))
	if atEnd == nil || afterUp == nil {
		t.Fatalf("no scroll marks:\n%s", screenText(m))
	}
	if n, _ := strconv.Atoi(atEnd[1]); afterUp[1] != strconv.Itoa(n-1) {
		t.Fatalf("up after End: %s lines above, was %s", afterUp[1], atEnd[1])
	}
}

func TestNoticeIsShown(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.Notice = "dreambridge did not shut down cleanly last time"
	if text := screenText(send(newModel(opt), size)); !strings.Contains(text, "⚠ dreambridge did not shut down cleanly last time") {
		t.Fatalf("picker:\n%s", text)
	}
}

func TestBatteryWarning(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.Start = &Choice{ModelPath: "m.gguf"}
	m := send(newModel(opt), size, startedMsg{}, tickMsg{},
		statsMsg{sample: sysstat.Sample{MemTotal: 16 << 30}, power: sysstat.Power{Known: true, OnBattery: true, Percent: 40}})
	text := screenText(m)
	if !strings.Contains(text, "Power battery 40%") || !strings.Contains(text, "On battery: plug in the charger") {
		t.Fatalf("no battery warning:\n%s", text)
	}
	m = send(m, statsMsg{sample: sysstat.Sample{MemTotal: 16 << 30}, power: sysstat.Power{Known: true, Percent: 100}})
	if text := screenText(m); strings.Contains(text, "On battery") || !strings.Contains(text, "Power AC 100%") {
		t.Fatalf("on AC:\n%s", text)
	}
}

func TestGPUModeMenu(t *testing.T) {
	// From the picker: s opens the menu, arrows move, enter picks the mode
	// for the next start.
	b := &fakeBackend{igpu: "AMD Radeon(TM) Graphics"}
	m := send(newModel(testOptions(t, b)), size, key("s"))
	if b.detects != 1 {
		t.Fatalf("opening the menu must look for the integrated GPU, %d calls", b.detects)
	}
	text := screenText(m)
	for _, want := range []string{"Choose the GPU mode", "› normal", "safe mode", "integrated GPU AMD Radeon(TM) Graphics:", "CPU only", "✓ selected"} {
		if !strings.Contains(text, want) {
			t.Fatalf("menu missing %q:\n%s", want, text)
		}
	}
	m = send(m, key("down"), key("down"), key("enter")) // normal → safe → integrated GPU
	if m.modeMenu || b.mode != ModeIGPU || b.restarts != 0 || !strings.Contains(screenText(m), "GPU mode: integrated GPU (AMD Radeon(TM) Graphics)") {
		t.Fatalf("mode %q restarts %d\n%s", b.mode, b.restarts, screenText(m))
	}

	// Esc closes the menu without changing anything.
	m = send(m, key("s"), key("down"), key("esc"))
	if m.modeMenu || b.mode != ModeIGPU {
		t.Fatalf("esc changed the mode to %q", b.mode)
	}

	// From the dashboard with a running sd-server: choosing restarts it.
	b = &fakeBackend{pid: 4242}
	opt := testOptions(t, b)
	opt.Start = &Choice{ModelPath: "m.gguf"}
	m = send(newModel(opt), size, startedMsg{}, tickMsg{}, key("s"))
	if !strings.Contains(screenText(m), "the running model restarts with it") {
		t.Fatalf("dashboard menu:\n%s", screenText(m))
	}
	m = send(m, key("down"))
	next, cmd := m.Update(key("enter"))
	m = run(t, next.(model), cmd)
	if b.mode != ModeSafe || b.restarts != 1 || !strings.Contains(screenText(m), "safe mode") {
		t.Fatalf("dashboard: mode %q restarts %d\n%s", b.mode, b.restarts, screenText(m))
	}
}

func TestGPUModeMenuSkipsUnavailableIGPU(t *testing.T) {
	b := &fakeBackend{} // no integrated GPU
	m := send(newModel(testOptions(t, b)), size, key("s"))
	if !strings.Contains(screenText(m), "not available on this computer") {
		t.Fatalf("menu:\n%s", screenText(m))
	}
	m = send(m, key("down"), key("down"), key("enter")) // normal → safe → (skip integrated) → CPU only
	if b.mode != ModeCPU {
		t.Fatalf("mode %q, want CPU only: the integrated GPU must be skipped", b.mode)
	}
}

func TestDashboardGPULine(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.Start = &Choice{ModelPath: "m.gguf"}
	// 80 columns: each GPU has its own line, so neither is cut off.
	m := send(newModel(opt), tea.WindowSizeMsg{Width: 80, Height: 30}, startedMsg{}, tickMsg{}, statsMsg{
		sample: sysstat.Sample{MemTotal: 16 << 30},
		gpus: []sysstat.GPU{
			{Name: "AMD Radeon RX 7600", Busy: 97, MemUsed: 6 << 30, MemTotal: 8 << 30, TempC: 81, PowerW: 92},
			{Name: "AMD Radeon(TM) Graphics", Busy: 3, TempC: -1, PowerW: -1},
		},
	})
	text := screenText(m)
	var dgpu, igpu bool
	for _, l := range strings.Split(text, "\n") {
		dgpu = dgpu || strings.HasPrefix(l, "GPU AMD Radeon RX 7600") && strings.HasSuffix(l, "97% · 6.0 GB/8.0 GB · 81 °C · 92 W")
		igpu = igpu || strings.HasPrefix(l, "AMD Radeon(TM) Graphics") && strings.HasSuffix(l, " 3%")
	}
	if !dgpu || !igpu {
		t.Errorf("dedicated %v, integrated %v:\n%s", dgpu, igpu, text)
	}
}

func TestAnalysisScreen(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.Start = &Choice{Fake: true}
	calls := 0
	opt.Analyze = func() diag.Analysis {
		calls++
		return diag.Analysis{
			Findings: []diag.Finding{
				{Severity: diag.SevProblem, Text: "The run of Nov 1 ended abruptly.", Hint: "Try the GPU mode menu."},
				{Severity: diag.SevWarn, Text: "Error: out of memory"},
			},
			Runs: []diag.RunSummary{{Started: time.Date(2026, 11, 1, 10, 0, 0, 0, time.Local), Model: "m.gguf", EndKnown: true, LastMonitor: "gpu0=\"90C\""}},
		}
	}
	m := newModel(opt)
	m = run(t, send(m, size, startedMsg{}), m.analyze())
	text := screenText(m)
	if !strings.Contains(text, "⚠ Analysis: The run of Nov 1 ended abruptly. (+1 more) (a: details)") {
		t.Fatalf("dashboard:\n%s", text)
	}
	if text := screenText(send(m, key("?"))); !strings.Contains(text, "Analysis") {
		t.Fatalf("the menu lacks the analysis:\n%s", text)
	}
	next, cmd := m.Update(key("a"))
	m = run(t, next.(model), cmd)
	text = screenText(m)
	for _, want := range []string{"Analysis", "Now", "nothing suspicious", "The run of Nov 1 ended abruptly.", "→ Try the GPU mode menu.",
		"Error: out of memory", "Recent runs", "Nov 1 10:00 ended abruptly m.gguf", "last readings: gpu0=\"90C\""} {
		if !strings.Contains(text, want) {
			t.Fatalf("analysis view lacks %q:\n%s", want, text)
		}
	}
	if calls != 2 {
		t.Fatalf("analyzed %d times, want 2 (start and open)", calls)
	}
	if mm := send(m, key("esc")); mm.showAnalysis {
		t.Fatal("esc did not close the analysis")
	}
	if mm := send(m, key("l")); mm.showAnalysis || !mm.logFull {
		t.Fatal("l from the analysis did not open the full log")
	}
}

func TestAnalysisLiveFindings(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.Start = &Choice{Fake: true}
	opt.Analyze = func() diag.Analysis { return diag.Analysis{} }
	g := sysstat.GPU{Name: "Test GPU", Busy: 100, TempC: 92, PowerW: -1, MemUsed: 79 << 27, MemTotal: 10 << 30}
	m := send(newModel(opt), size, startedMsg{},
		statsMsg{sample: sysstat.Sample{MemTotal: 16 << 30, MemUsed: 4 << 30}, gpus: []sysstat.GPU{g}}, key("a"))
	text := screenText(m)
	if !strings.Contains(text, "Test GPU is hot: 92 °C.") || !strings.Contains(text, "Test GPU's memory is nearly full") || strings.Contains(text, "computer's memory") {
		t.Fatalf("live findings:\n%s", text)
	}
}

func TestNoAnalysisWithoutAnalyzer(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.Start = &Choice{Fake: true}
	m := send(newModel(opt), size, startedMsg{}, key("a"))
	if m.showAnalysis || strings.Contains(screenText(m), "a analysis") {
		t.Fatal("analysis without an analyzer")
	}
}

func TestGPUModeMenuWhileLookingForIGPU(t *testing.T) {
	b := &fakeBackend{pending: true}
	text := screenText(send(newModel(testOptions(t, b)), size, key("s")))
	if !strings.Contains(text, "looking for an integrated GPU…") || strings.Contains(text, "no integrated GPU found") {
		t.Fatalf("menu:\n%s", text)
	}
}

func TestAnalysisWrapsLongFindings(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.Start = &Choice{Fake: true}
	long := "The run of Nov 28 15:24 (cyberrealisticXL_v60-q8_0-with-a-long-name.gguf, normal mode) ended abruptly during a generation, at step 5 of 20."
	opt.Analyze = func() diag.Analysis {
		return diag.Analysis{Findings: []diag.Finding{{Severity: diag.SevProblem, Text: long, Hint: "Try the GPU mode menu (s): safe mode, the integrated GPU, or CPU only."}}}
	}
	m := newModel(opt)
	m = run(t, send(m, tea.WindowSizeMsg{Width: 80, Height: 40}, startedMsg{}), m.analyze())
	next, cmd := m.Update(key("a"))
	m = run(t, next.(model), cmd)
	text := strings.Join(strings.Fields(screenText(m)), " ")
	if !strings.Contains(text, "at step 5 of 20.") || !strings.Contains(text, "or CPU only.") {
		t.Fatalf("cut off:\n%s", screenText(m))
	}
	for _, l := range strings.Split(visible(m.View().Content), "\n") {
		if ansi.StringWidth(l) > 80 {
			t.Fatalf("line wider than 80: %q", l)
		}
	}
}

func TestWrapStyledFitsTheWidth(t *testing.T) {
	text := strings.Repeat("word ", 60) + "end"
	for _, prefixes := range [][2]string{{"  ", "    "}, {"    last readings: ", "      "}} {
		lines := wrapStyled(dimStyle, prefixes[0], prefixes[1], text, 80)
		var words []string
		for _, l := range lines {
			l = visible(l)
			if ansi.StringWidth(l) > 80 {
				t.Fatalf("%q: line wider than 80: %q", prefixes[0], l)
			}
			words = append(words, strings.Fields(strings.TrimPrefix(l, prefixes[0]))...)
		}
		if got := strings.Join(words, " "); !strings.HasSuffix(got, "word end") {
			t.Fatalf("text lost: %q", got)
		}
	}
}

func TestAnalysisShowsWindowsRecords(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.Start = &Choice{Fake: true}
	power := diag.SystemEvent{Time: time.Date(2026, 11, 28, 14, 23, 0, 0, time.Local), Provider: "Microsoft-Windows-Kernel-Power", ID: 41, Level: 1,
		Data: map[string]string{"BugcheckCode": "0"}}
	opt.Analyze = func() diag.Analysis {
		return diag.Analysis{
			Runs:   []diag.RunSummary{{Started: time.Date(2026, 11, 28, 14, 0, 0, 0, time.Local), EndKnown: true, Model: "m.gguf", Events: []diag.SystemEvent{power}}},
			Events: []diag.SystemEvent{power},
		}
	}
	m := newModel(opt)
	m = run(t, send(m, size, startedMsg{}), m.analyze())
	next, cmd := m.Update(key("a"))
	text := screenText(run(t, next.(model), cmd))
	for _, want := range []string{"Windows: Nov 28 14:23:00 Kernel-Power 41:", "Windows crash records of the last 14 days"} {
		if !strings.Contains(text, want) {
			t.Fatalf("lacks %q:\n%s", want, text)
		}
	}
}

func TestPickerMarksWhichModelsFitTheGPU(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	opt.GPUMemory = func() (string, uint64) { return "Intel Iris Plus Graphics", 1536 << 20 }
	m := newModel(opt)
	msg := m.readGPUMemory()()
	m = send(m, size, msg)
	m = openGet(t, m)
	text := screenText(m)
	for _, want := range []string{"marks for Intel Iris Plus Graphics: about 1.5 GB", "✓ fits", "too big for this GPU"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, Catalog[0].Name) && !strings.Contains(line, "✓ fits") {
			t.Errorf("SDXS should fit 1.5 GB: %q", line)
		}
	}

	// The cursor on a model that does not fit explains why.
	for i, it := range m.items {
		if it.kind == itemCatalog && it.cat.File == "v1-5-pruned-emaonly-fp16.safetensors" {
			m.cursor = i
		}
	}
	if text := screenText(m); !strings.Contains(text, "Needs about 2.5 GB of GPU memory; this GPU has about 1.5 GB") {
		t.Errorf("no warning for a model that does not fit:\n%s", text)
	}
	if !strings.Contains(strings.Join(m.reportSections()[0].Lines, "\n"), "gpu memory for models: 1.5 GB (Intel Iris Plus Graphics)") {
		t.Errorf("report: %q", m.reportSections()[0].Lines)
	}

	// CPU only uses no GPU memory, so the marks go away.
	b.mode = ModeCPU
	m = send(m, tickMsg{})
	if text := screenText(m); strings.Contains(text, "fits") || strings.Contains(text, "too big") {
		t.Errorf("marks in CPU only mode:\n%s", text)
	}
}

func TestPickerHasNoMarksWhenGPUMemoryIsUnknown(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.GPUMemory = func() (string, uint64) { return "", 0 }
	m := newModel(opt)
	m = send(m, size, m.readGPUMemory()())
	if text := screenText(m); strings.Contains(text, "fits") || strings.Contains(text, "too big") {
		t.Errorf("marks without a known GPU memory:\n%s", text)
	}
	if !strings.Contains(strings.Join(m.reportSections()[0].Lines, "\n"), "gpu memory for models: unknown") {
		t.Errorf("report: %q", m.reportSections()[0].Lines)
	}
}

func TestFitWarningShowsUnderAModeNote(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	opt.GPUMemory = func() (string, uint64) { return "Intel Iris Plus Graphics", 1536 << 20 }
	m := newModel(opt)
	m = send(m, size, m.readGPUMemory()())
	m = openGet(t, m)

	// Choose safe mode in the picker: it leaves a note.
	m = send(m, key("s"))
	for AllModes[m.modeCursor] != ModeSafe {
		m = send(m, key("down"))
	}
	m = send(m, key("enter"))
	if b.mode != ModeSafe || m.note == "" {
		t.Fatalf("mode %q, note %q", b.mode, m.note)
	}
	// Move to SD 1.5 with the arrow keys.
	for m.items[m.cursor].cat.File != "v1-5-pruned-emaonly-fp16.safetensors" {
		m = send(m, key("down"))
	}
	text := screenText(m)
	if !strings.Contains(text, m.note) || !strings.Contains(text, "Needs about 2.5 GB of GPU memory") {
		t.Fatalf("the note hides the warning:\n%s", text)
	}
}

func TestPickerListsUpscalersApart(t *testing.T) {
	saved := UpscalerCatalog
	t.Cleanup(func() { UpscalerCatalog = saved })
	UpscalerCatalog = []CatalogModel{
		{Name: "Anime x4", File: "anime.pth", URL: "https://example.com/anime.pth", Size: 18 << 20, Note: "anime"},
		{Name: "Installed x4", File: "have.pth", URL: "https://example.com/have.pth", Size: 1},
	}
	opt := testOptions(t, &fakeBackend{})
	up := filepath.Join(opt.DownloadDir, UpscalersDir)
	os.MkdirAll(up, 0o755)
	os.WriteFile(filepath.Join(up, "have.pth"), []byte("x"), 0o644)
	var gotURL string
	opt.DownloadUpscaler = func(_ context.Context, url, name string, _ func(int64, int64)) (string, error) {
		gotURL = url
		return filepath.Join(up, name), nil
	}
	m := send(newModel(opt), size)
	m = openGet(t, m)
	text := screenText(m)
	for _, want := range []string{"Upscalers", "have", "installed", "⬇ Anime x4"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "⬇ Installed x4") {
		t.Errorf("an installed upscaler is offered for download:\n%s", text)
	}
	// Choosing the download fetches it into the upscalers folder.
	for i, it := range m.items {
		if it.kind == itemUpscalerCatalog {
			m.cursor = i
		}
	}
	next, cmd := m.Update(key("enter"))
	m = run(t, next.(model), cmd)
	if gotURL != "https://example.com/anime.pth" || !strings.Contains(m.note, "Clients pick an upscaler") {
		t.Fatalf("url %q, note %q", gotURL, m.note)
	}
}

func TestPickerHidesUpscalersWithoutSDServer(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.SDServer = ""
	os.MkdirAll(filepath.Join(opt.DownloadDir, UpscalersDir), 0o755)
	os.WriteFile(filepath.Join(opt.DownloadDir, UpscalersDir, "have.pth"), []byte("x"), 0o644)
	if text := screenText(openGet(t, send(newModel(opt), size))); strings.Contains(text, "Upscalers") {
		t.Fatalf("upscalers without sd-server:\n%s", text)
	}
}

func TestLoRAMenuTurnsLoRAsOnAndSetsTheirWeight(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	os.MkdirAll(filepath.Join(opt.DownloadDir, LoRAsDir), 0o755)
	os.WriteFile(filepath.Join(opt.DownloadDir, LoRAsDir, "pixel.safetensors"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(opt.DownloadDir, LoRAsDir, "zx.safetensors"), []byte("x"), 0o644)
	m := send(newModel(opt), size, key("w"))
	if text := screenText(m); !strings.Contains(text, "LoRAs") || !hasRow(text, "[ ]", "pixel") || !hasRow(text, "[ ]", "zx") {
		t.Fatalf("menu:\n%s", text)
	}
	m = send(m, key("space"))                                        // pixel on at 0.8
	m = send(m, key("right"))                                        // 0.9
	m = send(m, key("down"), key("space"), key("left"), key("left")) // zx on, 0.6
	got := b.LoRAs()
	if len(got) != 2 || got[0] != (LoRA{"pixel.safetensors", 0.9}) || got[1] != (LoRA{"zx.safetensors", 0.6}) {
		t.Fatalf("loras %+v", got)
	}
	if text := screenText(m); !strings.Contains(text, "weight 0.9") || !strings.Contains(text, "weight 0.6") {
		t.Fatalf("menu:\n%s", text)
	}
	m = send(m, key("space")) // zx off
	if got := b.LoRAs(); len(got) != 1 || got[0].Rel != "pixel.safetensors" {
		t.Fatalf("after turning zx off: %+v", got)
	}
	m = send(m, key("esc"))
	if m.loras != nil {
		t.Fatal("esc should close the menu")
	}
}

func TestLoRAMenuExplainsWhereLoRAsGo(t *testing.T) {
	m := send(newModel(testOptions(t, &fakeBackend{})), size, key("w"))
	if text := screenText(m); !strings.Contains(text, "No LoRAs installed") {
		t.Fatalf("menu:\n%s", text)
	}
}

func TestDashboardShowsActiveLoRAs(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "pixel"), 0o755)
	os.WriteFile(filepath.Join(dir, "pixel", "pixel-art-xl.safetensors"), []byte("x"), 0o644)
	b := &fakeBackend{loraDir: dir}
	b.loras = []LoRA{{Rel: "pixel/pixel-art-xl.safetensors", Weight: 0.8}}
	opt := testOptions(t, b)
	opt.Start = &Choice{Fake: true}
	m := send(newModel(opt), size)
	if text := screenText(m); !strings.Contains(text, "LoRAs pixel-art-xl 0.8") {
		t.Fatalf("dashboard:\n%s", text)
	}
}

func TestPickerListsLoRAsApart(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	os.MkdirAll(filepath.Join(opt.DownloadDir, LoRAsDir), 0o755)
	os.WriteFile(filepath.Join(opt.DownloadDir, LoRAsDir, "zx.safetensors"), []byte("x"), 0o644)
	var gotURL string
	opt.DownloadLoRA = func(_ context.Context, url, name string, _ func(int64, int64)) (string, error) {
		gotURL = url
		return filepath.Join(opt.DownloadDir, LoRAsDir, name), nil
	}
	m := send(newModel(opt), size)
	m = openGet(t, m)
	text := screenText(m)
	for _, want := range []string{"LoRAs", "zx", "for type unknown", "⬇ " + LoRACatalog[0].Name} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	for i, it := range m.items {
		if it.kind == itemLoRACatalog {
			m.cursor = i
			break // the first LoRA to download
		}
	}
	next, cmd := m.Update(key("enter"))
	m = run(t, next.(model), cmd)
	if gotURL != LoRACatalog[0].URL || !strings.Contains(m.note, "Turn it on with w") {
		t.Fatalf("url %q, note %q", gotURL, m.note)
	}
	// Enter on an installed LoRA opens the LoRA menu.
	for i, it := range m.items {
		if it.kind == itemLoRA {
			m.cursor = i
		}
	}
	m = send(m, key("enter"))
	if m.loras == nil {
		t.Fatal("enter on a LoRA should open the LoRA menu")
	}
}

func TestLoRAMenuListsTheRunningServersFolder(t *testing.T) {
	own := t.TempDir()
	os.WriteFile(filepath.Join(own, "mine.safetensors"), []byte("x"), 0o644)
	b := &fakeBackend{loraDir: own}
	opt := testOptions(t, b)
	os.MkdirAll(filepath.Join(opt.DownloadDir, LoRAsDir), 0o755)
	os.WriteFile(filepath.Join(opt.DownloadDir, LoRAsDir, "other.safetensors"), []byte("x"), 0o644)
	text := screenText(send(newModel(opt), size, key("w")))
	if !strings.Contains(text, "mine") || strings.Contains(text, "other") {
		t.Fatalf("menu:\n%s", text)
	}
}

func TestDashboardMarksLoRAsTheEngineIgnores(t *testing.T) {
	b := &fakeBackend{engine: "fake"}
	b.loras = []LoRA{{Rel: "pixel.safetensors", Weight: 0.8}}
	opt := testOptions(t, b)
	opt.Start = &Choice{Fake: true}
	m := send(newModel(opt), size)
	if text := screenText(m); !strings.Contains(text, "not applied: the fake engine ignores LoRAs") {
		t.Fatalf("dashboard:\n%s", text)
	}
	if text := screenText(send(m, key("w"))); !strings.Contains(text, "Not applied now") {
		t.Fatalf("menu:\n%s", text)
	}
}

func TestLoRAMenuScrollsToTheSelectedRow(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	dir := filepath.Join(opt.DownloadDir, LoRAsDir)
	os.MkdirAll(dir, 0o755)
	for i := 0; i < 20; i++ {
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("lora%02d.safetensors", i)), []byte("x"), 0o644)
	}
	m := send(newModel(opt), tea.WindowSizeMsg{Width: 100, Height: 14}, key("w"))
	for i := 0; i < 15; i++ {
		m = send(m, key("down"))
	}
	text := screenText(m)
	if !hasRow(text, "› [ ]", "lora15") || !strings.Contains(text, "more") {
		t.Fatalf("the selected LoRA is not on screen:\n%s", text)
	}
	if len(strings.Split(text, "\n")) > 14 {
		t.Fatalf("taller than the window:\n%s", text)
	}
}

func TestPickerScrollsToTheSelectedRow(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.DownloadLoRA = func(context.Context, string, string, func(int64, int64)) (string, error) { return "", nil }
	opt.DownloadUpscaler = opt.DownloadLoRA
	m := send(newModel(opt), tea.WindowSizeMsg{Width: 120, Height: 16})
	m = openGet(t, m)                     // the long list
	for i := 0; i < len(m.items)-1; i++ { // the list wraps around
		m = send(m, key("down"))
	}
	if m.cursor != len(m.items)-1 {
		t.Fatalf("cursor on %d, want the last row %d", m.cursor, len(m.items)-1)
	}
	text := screenText(m)
	if !strings.Contains(text, "› ⬇ "+LoRACatalog[len(LoRACatalog)-1].Name) || !strings.Contains(text, "more") {
		t.Fatalf("the selected row is not on screen:\n%s", text)
	}
}

// countingBackend counts Status calls, which scan the network interfaces.
type countingBackend struct {
	*fakeBackend
	statuses int
}

func (c *countingBackend) Status() Status {
	c.statuses++
	return c.fakeBackend.Status()
}

func TestPickerRedrawDoesNotAskStatusPerRow(t *testing.T) {
	cb := &countingBackend{fakeBackend: &fakeBackend{}}
	opt := testOptions(t, cb.fakeBackend)
	opt.Backend = cb
	opt.GPUMemory = func() (string, uint64) { return "GPU", 8 << 30 }
	m := newModel(opt)
	m = send(m, size, m.readGPUMemory()(), tickMsg{})
	cb.statuses = 0
	for i := 0; i < 5; i++ {
		m = send(m, key("down"))
		screenText(m)
	}
	if cb.statuses > 10 { // the header asks once per redraw; rows must not
		t.Fatalf("%d Status calls for 5 redraws with %d rows", cb.statuses, len(m.items))
	}
}

func TestNoFitMarksInCPUOnlyBeforeTheFirstTick(t *testing.T) {
	b := &fakeBackend{mode: ModeCPU}
	opt := testOptions(t, b)
	opt.GPUMemory = func() (string, uint64) { return "GPU", 1536 << 20 }
	m := newModel(opt)
	m = send(m, size, m.readGPUMemory()()) // no tickMsg yet
	if text := screenText(m); strings.Contains(text, "fits") || strings.Contains(text, "too big") {
		t.Fatalf("marks in CPU only mode before the first tick:\n%s", text)
	}
}

func wheelDown() tea.MouseWheelMsg { return tea.MouseWheelMsg{Button: tea.MouseWheelDown} }
func wheelUp() tea.MouseWheelMsg   { return tea.MouseWheelMsg{Button: tea.MouseWheelUp} }

func TestWheelMovesThroughThePicker(t *testing.T) {
	m := send(newModel(testOptions(t, &fakeBackend{})), size)
	start := m.cursor
	m = send(m, wheelDown(), wheelDown())
	if m.cursor != start+2 {
		t.Fatalf("cursor %d after two wheel turns from %d", m.cursor, start)
	}
	m = send(m, wheelUp())
	if m.cursor != start+1 {
		t.Fatalf("cursor %d after wheel up", m.cursor)
	}
}

func TestMouseIsOnUnlessTurnedOff(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	m := send(newModel(opt), size)
	if m.View().MouseMode != tea.MouseModeCellMotion {
		t.Fatal("mouse and touch input should be on")
	}
	opt.NoMouse = true
	if send(newModel(opt), size).View().MouseMode != tea.MouseModeNone {
		t.Fatal("-no-mouse should turn it off")
	}
}

// tap clicks the middle of the key in the key bar, as a finger would.
func tap(t *testing.T, m model, k string) model {
	t.Helper()
	f := m.footer()
	lines := f.lines(m.width)
	top := max(m.height, 1) - len(lines)
	for _, z := range keyZones(m.width, f.pairs...) {
		if z.key == k {
			return clickAt(m, tea.MouseClickMsg{X: (z.x0 + z.x1) / 2, Y: top + len(f.above) + z.line, Button: tea.MouseLeft})
		}
	}
	t.Fatalf("no %q in the key bar %v", k, f.pairs)
	return m
}

func TestTappingTheKeyBarPressesTheKey(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	opt.Start = &Choice{Fake: true}
	m := send(newModel(opt), size)
	m = tap(t, m, "?")
	if m.menu == nil {
		t.Fatal("tapping ? should open the menu")
	}
	m = tap(t, m, "esc")
	if m.menu != nil {
		t.Fatal("tapping esc should close it")
	}
	m = tap(t, m, "q")
	if !m.confirmQuit {
		t.Fatal("tapping q should ask to quit")
	}
	if text := screenText(m); !strings.Contains(text, "Stop dreambridge") {
		t.Fatalf("quit question:\n%s", text)
	}
	m = tap(t, m, "n")
	if m.confirmQuit {
		t.Fatal("tapping n should cancel quitting")
	}
}

func TestKeyBarWrapsSoEveryKeyCanBeTapped(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.Start = &Choice{Fake: true}
	m := send(newModel(opt), tea.WindowSizeMsg{Width: 30, Height: 30})
	lines := m.footer().lines(m.width)
	if len(lines) < 2 {
		t.Fatalf("a narrow screen should wrap the key bar: %q", lines)
	}
	for _, l := range lines {
		if strings.Contains(l, "…") {
			t.Fatalf("a key was cut off: %q", l)
		}
	}
	m = tap(t, m, "q") // on the last line
	if !m.confirmQuit {
		t.Fatal("q on a wrapped line should still work")
	}
}

func TestTapBetweenKeysDoesNothing(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.Start = &Choice{Fake: true}
	m := send(newModel(opt), size)
	f := m.footer()
	z := keyZones(m.width, f.pairs...)[0]
	top := m.height - len(f.lines(m.width))
	m = clickAt(m, tea.MouseClickMsg{X: z.x1, Y: top + z.line, Button: tea.MouseLeft}) // the gap after the first key
	if m.loras != nil || m.modeMenu || m.confirmQuit {
		t.Fatal("a tap between keys pressed something")
	}
}

// tapRow taps the picker row that shows item it.
func tapRow(t *testing.T, m model, it int) model {
	t.Helper()
	_, _, itemAt := m.pickerLayout()
	for y, i := range itemAt {
		if i == it {
			return clickAt(m, tea.MouseClickMsg{X: 5, Y: y, Button: tea.MouseLeft})
		}
	}
	t.Fatalf("item %d is not on screen", it)
	return m
}

func TestTappingAPickerRowSelectsThenChoosesIt(t *testing.T) {
	b := &fakeBackend{}
	m := send(newModel(testOptions(t, b)), size)
	fake := -1
	for i, it := range m.items {
		if it.kind == itemFake {
			fake = i
		}
	}
	m = tapRow(t, m, fake)
	if m.cursor != fake || len(b.used) != 0 {
		t.Fatalf("the first tap should only select: cursor %d, used %v", m.cursor, b.used)
	}
	m = tapRow(t, m, fake)
	if m.screen != screenRun {
		t.Fatalf("a second tap on the selected row should start it, screen %v", m.screen)
	}
}

func TestTappingARowInAScrolledPicker(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.DownloadLoRA = func(context.Context, string, string, func(int64, int64)) (string, error) { return "", nil }
	opt.DownloadUpscaler = opt.DownloadLoRA
	m := send(newModel(opt), tea.WindowSizeMsg{Width: 120, Height: 16})
	m = openGet(t, m) // the long list
	for i := 0; i < len(m.items)-3; i++ {
		m = send(m, key("down"))
	}
	want := m.cursor - 2
	m = tapRow(t, m, want)
	if m.cursor != want {
		t.Fatalf("cursor %d, want %d", m.cursor, want)
	}
	if text := screenText(m); !strings.Contains(text, "› ") {
		t.Fatalf("the tapped row is not marked:\n%s", text)
	}
}

func TestTappingLoRAMenuRows(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	dir := filepath.Join(opt.DownloadDir, LoRAsDir)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "a.safetensors"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.safetensors"), []byte("x"), 0o644)
	m := send(newModel(opt), size, key("w"))
	_, rowAt := m.loraMenuLayout()
	yOf := func(i int) int {
		for y, r := range rowAt {
			if r == i {
				return y
			}
		}
		t.Fatalf("LoRA %d is not on screen", i)
		return 0
	}
	click := func(m model, y int) model { return clickAt(m, tea.MouseClickMsg{X: 4, Y: y, Button: tea.MouseLeft}) }
	m = click(m, yOf(1)) // select b
	if m.loras.cursor != 1 || len(b.LoRAs()) != 0 {
		t.Fatalf("first tap: cursor %d, loras %v", m.loras.cursor, b.LoRAs())
	}
	m = click(m, yOf(1)) // turn b on
	m = tap(t, m, "+")
	m = tap(t, m, "+")
	if got := b.LoRAs(); len(got) != 1 || got[0] != (LoRA{"b.safetensors", 1.0}) {
		t.Fatalf("after tapping b and + twice: %+v", got)
	}
	m = tap(t, m, "-")
	if got := b.LoRAs(); got[0].Weight != 0.9 {
		t.Fatalf("after -: %+v", got)
	}
}

func TestTappingGPUModeRows(t *testing.T) {
	b := &fakeBackend{}
	m := send(newModel(testOptions(t, b)), size, key("s"))
	safe := -1
	for i, mode := range AllModes {
		if mode == ModeSafe {
			safe = i
		}
	}
	click := func(m model) model { return clickAt(m, tea.MouseClickMsg{X: 4, Y: 2 + safe, Button: tea.MouseLeft}) }
	m = click(m)
	if m.modeCursor != safe || b.mode == ModeSafe {
		t.Fatalf("first tap should select safe: cursor %d, mode %q", m.modeCursor, b.mode)
	}
	m = click(m)
	if b.mode != ModeSafe || m.modeMenu {
		t.Fatalf("second tap should choose safe: mode %q, menu open %v", b.mode, m.modeMenu)
	}
}

func TestTappingUpAndDownMoves(t *testing.T) {
	m := send(newModel(testOptions(t, &fakeBackend{})), size)
	start := m.cursor
	m = tap(t, m, "↓")
	m = tap(t, m, "↓")
	if m.cursor != start+2 {
		t.Fatalf("cursor %d after tapping ↓ twice from %d", m.cursor, start)
	}
	m = tap(t, m, "↑")
	if m.cursor != start+1 {
		t.Fatalf("cursor %d after tapping ↑", m.cursor)
	}
}

func TestScrollWindowKeepsTheCursorWithLittleRoom(t *testing.T) {
	rows := []string{"a", "b", "c", "d", "e"}
	for room := 1; room <= 2; room++ {
		for cursor := range rows {
			got, first := scrollWindowAt(rows, cursor, room)
			if len(got) != room || cursor < first || cursor >= first+room {
				t.Fatalf("room %d, cursor %d: rows %v from %d", room, cursor, got, first)
			}
		}
	}
}

// clickAt taps like the program does: through the drawn frame's OnMouse,
// a press and a release at the same place.
func clickAt(m model, msg tea.MouseClickMsg) model {
	v := m.View()
	return sendMouse(m, v, msg, tea.MouseReleaseMsg(msg))
}

// sendMouse passes mouse messages through frame v's OnMouse, as Bubble Tea
// does with the frame on screen, and sends what it returns to the model.
func sendMouse(m model, v tea.View, msgs ...tea.MouseMsg) model {
	for _, msg := range msgs {
		if v.OnMouse == nil {
			continue
		}
		if cmd := v.OnMouse(msg); cmd != nil {
			m = send(m, cmd())
		}
	}
	return m
}

func TestTapUsesTheKeyBarThatWasDrawn(t *testing.T) {
	b := &fakeBackend{}
	m := send(newModel(testOptions(t, b)), size)
	frame := m.View() // the main list: no "esc back" key
	var quit keyZone
	for _, z := range keyZones(m.width, m.footer().pairs...) {
		if z.key == "q" {
			quit = z
		}
	}
	top := m.height - len(m.footer().lines(m.width))
	m.canBack = true // after drawing, before the tap: the key bar gains "esc back"
	m.View()         // a newer frame, queued but not on screen yet
	press := tea.MouseClickMsg{X: (quit.x0 + quit.x1) / 2, Y: top + quit.line, Button: tea.MouseLeft}
	m = sendMouse(m, frame, press, tea.MouseReleaseMsg(press))
	if !m.confirmQuit {
		t.Fatal("tapping the drawn \"q quit\" key did not ask to quit")
	}
}

func TestADragOffTheSelectedRowDoesNotChooseIt(t *testing.T) {
	b := &fakeBackend{}
	m := send(newModel(testOptions(t, b)), size)
	_, _, itemAt := m.pickerLayout()
	y := -1
	for line, it := range itemAt {
		if it == m.cursor {
			y = line
		}
	}
	frame := m.View()
	m = sendMouse(m, frame, tea.MouseClickMsg{X: 5, Y: y, Button: tea.MouseLeft}) // touch the selected row
	if m.screen != screenPicker || len(b.used) != 0 {
		t.Fatal("a press alone must not choose the row")
	}
	m = sendMouse(m, m.View(), tea.MouseReleaseMsg{X: 5, Y: m.height - 3, Button: tea.MouseLeft}) // lift elsewhere
	if m.screen != screenPicker || len(b.used) != 0 {
		t.Fatal("a drag that ends elsewhere must not choose the row")
	}
}

func TestTheDashboardKeyBarStaysTheSame(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	opt.Start = &Choice{Fake: true}
	opt.Analyze = func() diag.Analysis { return diag.Analysis{} }
	m := send(newModel(opt), tea.WindowSizeMsg{Width: 80, Height: 30}, startedMsg{})
	before := m.footer().lines(m.width)
	b.fails = append(b.fails, diag.Failure{Kind: diag.KindGenerate, Error: "boom"})
	after := m.footer().lines(m.width)
	if len(before) != 1 || strings.Join(before, "\n") != strings.Join(after, "\n") {
		t.Fatalf("the key bar should be one line that a failure does not change:\n%q\n%q", before, after)
	}
}

func TestEdgeRowsOfASmallWindowCanBeTapped(t *testing.T) {
	if !hasMoreLine(5, 0, 2, 10) || !hasMoreLine(5, 4, 2, 10) || hasMoreLine(5, 2, 2, 10) {
		t.Fatal("a 5-row window has more lines at its cut edges only")
	}
	for shown := 1; shown <= 2; shown++ {
		for r := 0; r < shown; r++ {
			if hasMoreLine(shown, r, 3, 10) {
				t.Fatalf("a %d-row window draws no more lines, but row %d was taken for one", shown, r)
			}
		}
	}
}

func TestARescanBetweenPressAndReleaseCancelsTheTap(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	other := filepath.Join(opt.ModelDirs[0], "z-other.gguf")
	os.WriteFile(other, []byte("x"), 0o644)
	m := send(newModel(opt), size)
	// Select the first model, then press it again to start it.
	_, _, itemAt := m.pickerLayout()
	y := -1
	for line, it := range itemAt {
		if it == m.cursor {
			y = line
		}
	}
	press := tea.MouseClickMsg{X: 5, Y: y, Button: tea.MouseLeft}
	m = sendMouse(m, m.View(), press)
	// The first model's file goes away and a rescan puts the other one on
	// the same row before the finger lifts.
	os.Remove(filepath.Join(opt.ModelDirs[0], "local-model.gguf"))
	m = send(m, key("r"))
	m = sendMouse(m, m.View(), tea.MouseReleaseMsg(press))
	if len(b.used) != 0 || m.screen != screenPicker {
		t.Fatalf("the release started %v, a model that was not pressed", b.used)
	}
}

func TestReleasingAnotherButtonDoesNotTap(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	opt.Start = &Choice{Fake: true}
	m := send(newModel(opt), size)
	f := m.footer()
	var z keyZone
	for _, kz := range keyZones(m.width, f.pairs...) {
		if kz.key == "?" {
			z = kz
		}
	}
	top := m.height - len(f.lines(m.width))
	at := tea.Mouse{X: (z.x0 + z.x1) / 2, Y: top + z.line}
	v := m.View()
	left, right := at, at
	left.Button, right.Button = tea.MouseLeft, tea.MouseRight
	m = sendMouse(m, v, tea.MouseClickMsg(left), tea.MouseReleaseMsg(right))
	if m.menu != nil {
		t.Fatal("releasing the right button pressed the key while the left one is down")
	}
	noButton := at
	m = sendMouse(m, v, tea.MouseClickMsg(left), tea.MouseReleaseMsg(noButton))
	if m.menu == nil {
		t.Fatal("a release that names no button should complete the tap")
	}
}

// writeHeaderOnly writes a safetensors file with only a header, enough for
// modelinfo to tell its family.
func writeHeaderOnly(t *testing.T, path string, tensors map[string][]int64) {
	t.Helper()
	h := map[string]any{}
	for k, shape := range tensors {
		h[k] = map[string]any{"dtype": "F16", "shape": shape, "data_offsets": []int{0, 0}}
	}
	raw, _ := json.Marshal(h)
	buf := make([]byte, 8)
	binary.LittleEndian.PutUint64(buf, uint64(len(raw)))
	if err := os.WriteFile(path, append(buf, raw...), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPickerShowsModelAndLoRAFamilies(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	models := opt.ModelDirs[0]
	writeHeaderOnly(t, filepath.Join(models, "photo.safetensors"), map[string][]int64{
		"model.diffusion_model.input_blocks.4.1.transformer_blocks.0.attn2.to_k.weight": {640, 2048},
	})
	os.WriteFile(filepath.Join(models, "PixelartSpritesheet_V.1.ckpt"), []byte("x"), 0o644) // known from the catalog
	os.MkdirAll(filepath.Join(models, LoRAsDir), 0o755)
	writeHeaderOnly(t, filepath.Join(models, LoRAsDir, "style.safetensors"), map[string][]int64{
		"lora_unet_down_blocks_0_attentions_0_transformer_blocks_0_attn2_to_k.lora_down.weight": {8, 768},
	})
	m := send(newModel(opt), tea.WindowSizeMsg{Width: 160, Height: 50})
	text := screenText(m) + "\n" + screenText(openGet(t, m)) // models, then LoRAs in the Get list
	want := map[string]string{
		"photo.safetensors":            "SDXL",
		"PixelartSpritesheet_V.1.ckpt": "SD 1.5",
		"local-model.gguf":             "type unknown",
		"style ":                       "for SD 1.5",
	}
	for name, family := range want {
		found := false
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, name) && strings.Contains(line, family) {
				found = true
			}
		}
		if !found {
			t.Errorf("no row with %q and %q in:\n%s", name, family, text)
		}
	}
}

func TestLoRAMenuMarksWhichLoRAsFitTheModel(t *testing.T) {
	b := &fakeBackend{family: modelinfo.SDXL, familySure: modelinfo.SDXL, loraDir: "x"}
	opt := testOptions(t, b)
	dir := t.TempDir()
	b.loraDir = dir
	writeHeaderOnly(t, filepath.Join(dir, "sd15-style.safetensors"), map[string][]int64{
		"lora_unet_down_blocks_0_attentions_0_transformer_blocks_0_attn2_to_k.lora_down.weight": {8, 768},
	})
	writeHeaderOnly(t, filepath.Join(dir, "xl-style.safetensors"), map[string][]int64{
		"lora_unet_input_blocks_4_1_transformer_blocks_0_attn2_to_k.lora_down.weight": {16, 2048},
	})
	opt.Start = &Choice{Fake: true}
	m := send(newModel(opt), tea.WindowSizeMsg{Width: 160, Height: 40})
	if text := screenText(m); !strings.Contains(text, "m.gguf") || !strings.Contains(text, "(SDXL)") {
		t.Fatalf("the dashboard should show the model's family:\n%s", text)
	}
	m = send(m, key("w"), tea.WindowSizeMsg{Width: 80, Height: 40}) // an 80-column terminal
	text := screenText(m)
	rows := map[string]string{"sd15-style": "⚠ for SD 1.5", "xl-style": "✓ for SDXL"}
	for name, mark := range rows {
		found := false
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, name) && strings.Contains(line, mark) {
				found = true
			}
		}
		if !found {
			t.Errorf("no %q row with %q:\n%s", name, mark, text)
		}
	}
	m = send(m, key("space")) // turn on the SD 1.5 LoRA, the first row
	if text := strings.Join(strings.Fields(screenText(m)), " "); !strings.Contains(text, "sd15-style is for SD 1.5 models, but m.gguf is SDXL: it stays selected but is not applied to this model.") {
		t.Fatalf("no warning for a LoRA that does not fit:\n%s", text)
	}
}

// hasRow reports whether one line of text contains all parts.
func hasRow(text string, parts ...string) bool {
	for _, line := range strings.Split(text, "\n") {
		all := true
		for _, p := range parts {
			all = all && strings.Contains(line, p)
		}
		if all {
			return true
		}
	}
	return false
}

func TestDashboardWarnsAboutLoRAsForAnotherFamily(t *testing.T) {
	dir := t.TempDir()
	writeHeaderOnly(t, filepath.Join(dir, "sd15-style.safetensors"), map[string][]int64{
		"lora_unet_down_blocks_0_attentions_0_transformer_blocks_0_attn2_to_k.lora_down.weight": {8, 768},
	})
	writeHeaderOnly(t, filepath.Join(dir, "xl-style.safetensors"), map[string][]int64{
		"lora_unet_input_blocks_4_1_transformer_blocks_0_attn2_to_k.lora_down.weight": {16, 2048},
	})
	b := &fakeBackend{family: modelinfo.SDXL, familySure: modelinfo.SDXL, loraDir: dir}
	b.loras = []LoRA{{Rel: "sd15-style.safetensors", Weight: 0.8}, {Rel: "xl-style.safetensors", Weight: 0.7}, {Rel: "deleted.safetensors", Weight: 1}}
	opt := testOptions(t, b)
	opt.Start = &Choice{Fake: true}
	text := screenText(send(newModel(opt), tea.WindowSizeMsg{Width: 200, Height: 40}))
	if !strings.Contains(text, "⚠ sd15-style (for SD 1.5: not applied to this SDXL model)") || !strings.Contains(text, "xl-style 0.7 ✓") ||
		!strings.Contains(text, "⚠ deleted (file missing: not applied)") {
		t.Fatalf("dashboard:\n%s", text)
	}
}

func TestPickerWarnsBeforeStartingAModelThatDoesNotFitTheLoRAs(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	models := opt.ModelDirs[0]
	writeHeaderOnly(t, filepath.Join(models, "photo-xl.safetensors"), map[string][]int64{
		"model.diffusion_model.input_blocks.4.1.transformer_blocks.0.attn2.to_k.weight": {640, 2048},
	})
	os.MkdirAll(filepath.Join(models, LoRAsDir), 0o755)
	writeHeaderOnly(t, filepath.Join(models, LoRAsDir, "sd15-style.safetensors"), map[string][]int64{
		"lora_unet_down_blocks_0_attentions_0_transformer_blocks_0_attn2_to_k.lora_down.weight": {8, 768},
	})
	b.loras = []LoRA{{Rel: "sd15-style.safetensors", Weight: 0.8}}
	m := send(newModel(opt), tea.WindowSizeMsg{Width: 200, Height: 50})
	for i, it := range m.items {
		if it.kind == itemLocal && filepath.Base(it.path) == "photo-xl.safetensors" {
			m.cursor = i
		}
	}
	if text := screenText(m); !strings.Contains(text, "The active LoRA sd15-style (SD 1.5) does not fit this SDXL model") {
		t.Fatalf("no warning before starting:\n%s", text)
	}
	// On a model it fits (an SD 1.5 catalog download), no warning.
	m = openGet(t, m)
	for i, it := range m.items {
		if it.kind == itemCatalog && it.cat.Family == modelinfo.SD15 {
			m.cursor = i
			break
		}
	}
	if text := screenText(m); strings.Contains(text, "The active LoRA") {
		t.Fatalf("a warning for a model the LoRA fits:\n%s", text)
	}
}

func TestManyMismatchedLoRAsMakeOneWarningLine(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	models := opt.ModelDirs[0]
	writeHeaderOnly(t, filepath.Join(models, "photo-xl.safetensors"), map[string][]int64{
		"model.diffusion_model.input_blocks.4.1.transformer_blocks.0.attn2.to_k.weight": {640, 2048},
	})
	os.MkdirAll(filepath.Join(models, LoRAsDir), 0o755)
	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("sd15-%d.safetensors", i)
		writeHeaderOnly(t, filepath.Join(models, LoRAsDir, name), map[string][]int64{
			"lora_unet_down_blocks_0_attentions_0_transformer_blocks_0_attn2_to_k.lora_down.weight": {8, 768},
		})
		b.loras = append(b.loras, LoRA{Rel: name, Weight: 0.8})
	}
	m := send(newModel(opt), tea.WindowSizeMsg{Width: 400, Height: 14})
	for i, it := range m.items {
		if it.kind == itemLocal && filepath.Base(it.path) == "photo-xl.safetensors" {
			m.cursor = i
		}
	}
	text := screenText(m)
	if strings.Count(text, "do not fit") != 1 || !strings.Contains(text, "6 active LoRAs") {
		t.Fatalf("want one summary line:\n%s", text)
	}
	if !hasRow(text, "› ", "photo-xl.safetensors") {
		t.Fatalf("the selected model is off screen:\n%s", text)
	}
}

func TestAPathEnteredModelWarnsAboutLoRAsFirst(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	models := opt.ModelDirs[0]
	elsewhere := filepath.Join(t.TempDir(), "photo-xl.safetensors")
	writeHeaderOnly(t, elsewhere, map[string][]int64{
		"model.diffusion_model.input_blocks.4.1.transformer_blocks.0.attn2.to_k.weight": {640, 2048},
	})
	os.MkdirAll(filepath.Join(models, LoRAsDir), 0o755)
	writeHeaderOnly(t, filepath.Join(models, LoRAsDir, "sd15-style.safetensors"), map[string][]int64{
		"lora_unet_down_blocks_0_attentions_0_transformer_blocks_0_attn2_to_k.lora_down.weight": {8, 768},
	})
	b.loras = []LoRA{{Rel: "sd15-style.safetensors", Weight: 0.8}}
	m := send(newModel(opt), tea.WindowSizeMsg{Width: 200, Height: 50})
	for i, it := range m.items {
		if it.kind == itemPath {
			m.cursor = i
		}
	}
	m = send(m, key("enter"), tea.PasteMsg{Content: elsewhere}, key("enter"))
	if len(b.used) != 0 || m.screen != screenPicker {
		t.Fatal("the first Enter should warn, not start")
	}
	if text := screenText(m); !strings.Contains(text, "does not fit this SDXL model") || !strings.Contains(text, "Press Enter again") {
		t.Fatalf("no warning:\n%s", text)
	}
	next, cmd := m.Update(key("enter"))
	m = next.(model)
	if m.screen != screenRun || cmd == nil {
		t.Fatalf("the second Enter should start it, screen %v", m.screen)
	}
}

func TestDashboardSaysMayNotFitForANameGuess(t *testing.T) {
	dir := t.TempDir()
	writeHeaderOnly(t, filepath.Join(dir, "sd15-style.safetensors"), map[string][]int64{
		"lora_unet_down_blocks_0_attentions_0_transformer_blocks_0_attn2_to_k.lora_down.weight": {8, 768},
	})
	// The model looks SDXL only by its name: the bridge still sends the LoRA.
	b := &fakeBackend{family: modelinfo.SDXL, loraDir: dir}
	b.loras = []LoRA{{Rel: "sd15-style.safetensors", Weight: 0.8}}
	opt := testOptions(t, b)
	opt.Start = &Choice{Fake: true}
	text := screenText(send(newModel(opt), tea.WindowSizeMsg{Width: 200, Height: 40}))
	if strings.Contains(text, "not applied") || !strings.Contains(text, "may be for SD 1.5") {
		t.Fatalf("dashboard:\n%s", text)
	}
}

func TestDownloadShowsItsStatusWhileResuming(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	release := make(chan struct{})
	opt.Download = func(ctx context.Context, url, name string, progress func(int64, int64)) (string, error) {
		progress(100<<20, 6<<30)
		// The downloader reports a drop through the context's status.
		dl.ReportStatus(ctx, "connection stalled (no data for 30s); resuming in 2s (1/5)")
		<-release
		return "", errors.New("stopped")
	}
	m := send(newModel(opt), size)
	m = openGet(t, m)
	for i, it := range m.items {
		if it.kind == itemCatalog {
			m.cursor = i
			break
		}
	}
	next, cmd := m.Update(key("enter"))
	m = next.(model)
	for i := 0; i < 2; i++ { // the progress, then the status
		next, cmd = m.Update(cmd())
		m = next.(model)
	}
	if text := screenText(m); !strings.Contains(text, "connection stalled (no data for 30s); resuming in 2s (1/5)") {
		t.Fatalf("no resume status:\n%s", text)
	}
	close(release)
}

func TestPickerStartsOnTheLastModel(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	second := filepath.Join(opt.ModelDirs[0], "z-second.gguf")
	os.WriteFile(second, []byte("x"), 0o644)
	opt.LastModel = second
	m := send(newModel(opt), size)
	if m.items[m.cursor].path != second {
		t.Fatalf("cursor on %q, want the last model %q", m.items[m.cursor].path, second)
	}
	opt.LastModel = filepath.Join(opt.ModelDirs[0], "gone.gguf") // deleted since
	if m := send(newModel(opt), size); m.items[m.cursor].kind != itemLocal {
		t.Fatal("a missing last model should leave the usual start")
	}
}

func TestResetSettingsAsksFirst(t *testing.T) {
	b := &fakeBackend{mode: ModeCPU, loras: []LoRA{{Rel: "a.safetensors", Weight: 1}}}
	m := send(newModel(testOptions(t, b)), size, key("x"))
	if text := screenText(m); !strings.Contains(text, "Reset settings to defaults") {
		t.Fatalf("no question:\n%s", text)
	}
	m = send(m, key("n"))
	if b.resets != 0 || len(b.LoRAs()) != 1 {
		t.Fatal("n must not reset")
	}
	m = send(m, key("x"))
	m = tap(t, m, "y") // the question can be tapped too
	if b.resets != 1 || len(b.LoRAs()) != 0 || !strings.Contains(m.note, "Settings reset") {
		t.Fatalf("resets %d, loras %v, note %q", b.resets, b.LoRAs(), m.note)
	}
}

func TestOnlyAnExplicitYesResetsSettings(t *testing.T) {
	b := &fakeBackend{}
	m := send(newModel(testOptions(t, b)), size, key("x"), key("enter"))
	if b.resets != 0 {
		t.Fatal("Enter must not reset the settings")
	}
	// A tap on the selected row while the question is open: no reset.
	m = send(m, key("x"))
	_, _, itemAt := m.pickerLayout()
	for y, it := range itemAt {
		if it == m.cursor {
			m = clickAt(m, tea.MouseClickMsg{X: 5, Y: y, Button: tea.MouseLeft})
		}
	}
	if b.resets != 0 || len(b.used) != 0 {
		t.Fatalf("a row tap during the question: resets %d, started %v", b.resets, b.used)
	}
}

func TestTheLastModelFromElsewhereIsListed(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	elsewhere := filepath.Join(t.TempDir(), "my-model.gguf") // not in the models folders
	os.WriteFile(elsewhere, []byte("x"), 0o644)
	opt.LastModel = elsewhere
	m := send(newModel(opt), size)
	if it := m.items[m.cursor]; it.kind != itemLocal || it.path != elsewhere {
		t.Fatalf("cursor on %+v, want the last model from elsewhere", it)
	}
	// A trip to the Get list and back, or a rescan, keeps it listed.
	m = send(openGet(t, m), key("esc"))
	if it := m.items[m.cursor]; it.kind != itemGet {
		t.Fatalf("back from Get: cursor on %+v, want the Get row", it)
	}
	m = send(m, key("r"))
	if !slices.ContainsFunc(m.items, func(it item) bool { return it.path == elsewhere }) {
		t.Fatal("the last model from elsewhere left the list")
	}
}

func TestADownloadedLoRAIsNotListedAsAModel(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	lora := filepath.Join(opt.ModelDirs[0], LoRAsDir, "style.safetensors")
	os.MkdirAll(filepath.Dir(lora), 0o755)
	os.WriteFile(lora, []byte("x"), 0o644)
	m := send(newModel(opt), size)
	m.buildItems(lora) // as after downloading it
	m = send(m, key("esc"))
	for _, it := range m.items {
		if it.kind == itemLocal && it.path == lora {
			t.Fatal("a LoRA was listed as a model")
		}
	}
}

func TestAResetThatCannotBeSavedSaysSo(t *testing.T) {
	b := &fakeBackend{resetErr: errors.New("permission denied")}
	m := send(newModel(testOptions(t, b)), size, key("x"), key("y"))
	if !m.noteErr || !strings.Contains(m.note, "for this run only") || !strings.Contains(m.note, "permission denied") {
		t.Fatalf("note %q", m.note)
	}
}

func TestDashboardShowsWhatSDServerAppliedOfEachLoRA(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"good.safetensors", "dud.safetensors", "half.safetensors", "part.safetensors"} {
		os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644)
	}
	b := &fakeBackend{loraDir: dir, loraResults: map[string]LoRAResult{
		"good.safetensors": {Applied: 722, Total: 722},
		"dud.safetensors":  {Applied: 0, Total: 192},
		"half.safetensors": {Applied: 22, Skipped: 700, Total: 722},
		"part.safetensors": {Applied: 22, Total: 722}, // "Only (22 / 722)", nothing skipped
	}}
	b.loras = []LoRA{{Rel: "good.safetensors", Weight: 0.8}, {Rel: "dud.safetensors", Weight: 1}, {Rel: "half.safetensors", Weight: 1}, {Rel: "part.safetensors", Weight: 1}}
	opt := testOptions(t, b)
	opt.Start = &Choice{Fake: true}
	text := screenText(send(newModel(opt), tea.WindowSizeMsg{Width: 400, Height: 40}))
	for _, want := range []string{"good 0.8 ✓ applied 722/722", "dud 1.0 (sd-server applied none of its 192 parts", "half 1.0 (sd-server skipped 700 of 722 parts", "part 1.0 (sd-server applied only 22 of 722 parts)"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}

func TestDiagnosticViewsHaveATappableBack(t *testing.T) {
	b := &fakeBackend{}
	for i := 0; i < 40; i++ {
		b.fails = append(b.fails, diag.Failure{Kind: diag.KindGenerate, Error: fmt.Sprintf("failure %d", i)})
	}
	opt := testOptions(t, b)
	opt.Start = &Choice{Fake: true}
	m := send(newModel(opt), size, key("f"))
	if !m.showFails {
		t.Fatal("f should open the failures")
	}
	m = tap(t, m, "pgdown")
	if m.failScroll == 0 {
		t.Fatal("tapping page down should scroll the failures")
	}
	m = tap(t, m, "esc")
	if m.showFails {
		t.Fatal("tapping back should close the failures")
	}
}

func TestEnterTogglesTheSelectedLoRA(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	os.MkdirAll(filepath.Join(opt.DownloadDir, LoRAsDir), 0o755)
	os.WriteFile(filepath.Join(opt.DownloadDir, LoRAsDir, "a.safetensors"), []byte("x"), 0o644)
	m := send(newModel(opt), size, key("w"), key("enter"))
	if m.loras == nil || len(b.LoRAs()) != 1 {
		t.Fatalf("Enter should turn the LoRA on and keep the menu open: menu %v, loras %v", m.loras != nil, b.LoRAs())
	}
	m = send(m, key("esc"))
	if m.loras != nil {
		t.Fatal("esc closes the menu")
	}
}

func TestPickerShowsTheSelectedItemsDetailsBelowTheList(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	m := send(newModel(opt), size)
	local := filepath.Join(filepath.Base(filepath.Dir(m.items[m.cursor].path)), filepath.Base(m.items[m.cursor].path))
	if text := screenText(m); !strings.Contains(text, local) {
		t.Fatalf("the selected model's path is not shown:\n%s", text)
	}
	m = openGet(t, m)
	for i, it := range m.items {
		if it.kind == itemCatalog {
			m.cursor = i
			break
		}
	}
	if text := screenText(m); !strings.Contains(text, m.items[m.cursor].cat.Note) {
		t.Fatalf("the selected download's note is not shown:\n%s", text)
	}
}

func TestTheMenuListsTheScreensActions(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	opt.Start = &Choice{Fake: true}
	opt.Analyze = func() diag.Analysis { return diag.Analysis{} }
	m := send(newModel(opt), size, startedMsg{}, key("?"))
	text := screenText(m)
	for _, want := range []string{"Menu", "GPU mode", "LoRAs", "Change model", "Test image", "Open the outputs folder", "Diagnostics", "Full log", "Analysis", "Save a diagnostics report"} {
		if !strings.Contains(text, want) {
			t.Errorf("dashboard menu lacks %q:\n%s", want, text)
		}
	}
	if m = send(m, key("esc")); m.menu != nil {
		t.Fatal("esc should close the menu")
	}
	// Enter runs the selected entry: the first is the GPU mode.
	if m = send(m, key("?"), key("enter")); m.menu != nil || !m.modeMenu {
		t.Fatal("enter on GPU mode should close the menu and open the GPU modes")
	}
	// An entry's key runs it too.
	if m = send(m, key("esc"), key("?"), key("l")); m.menu != nil || !m.logFull {
		t.Fatal("l in the menu should open the full log")
	}
}

func TestThePickerMenu(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	m := send(newModel(opt), size, key("?"))
	text := screenText(m)
	for _, want := range []string{"GPU mode", "LoRAs", "Get models, LoRAs and upscalers", "Rescan the model folders", "Reset settings"} {
		if !strings.Contains(text, want) {
			t.Errorf("picker menu lacks %q:\n%s", want, text)
		}
	}
	if m = send(m, key("x")); m.menu != nil || !m.confirmReset {
		t.Fatal("reset settings from the menu should ask first")
	}
	m = send(m, key("n"), key("?"), key("g"))
	if m.menu != nil || !m.getView {
		t.Fatal("g in the menu should open the Get list")
	}
}

func TestTappingAMenuRowSelectsThenRunsIt(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	opt.Start = &Choice{Fake: true}
	m := send(newModel(opt), size, startedMsg{}, key("?"))
	_, rows := m.menuLayout()
	y := -1
	for line, r := range rows {
		if m.menu.entries[r].key == "w" {
			y = line
		}
	}
	if y < 0 {
		t.Fatal("no LoRAs row")
	}
	m = clickAt(m, tea.MouseClickMsg{X: 5, Y: y, Button: tea.MouseLeft})
	if m.menu == nil || m.menu.entries[m.menu.cursor].key != "w" {
		t.Fatal("the first tap should select the row")
	}
	m = clickAt(m, tea.MouseClickMsg{X: 5, Y: y, Button: tea.MouseLeft})
	if m.menu != nil || m.loras == nil {
		t.Fatal("the second tap should run it: the LoRA menu")
	}
}

func TestTheMenuScrollsOnAShortScreen(t *testing.T) {
	b := &fakeBackend{}
	opt := testOptions(t, b)
	opt.Start = &Choice{Fake: true}
	opt.Analyze = func() diag.Analysis { return diag.Analysis{} }
	m := send(newModel(opt), tea.WindowSizeMsg{Width: 80, Height: 10}, startedMsg{}, key("?"))
	for range len(m.menu.entries) - 1 {
		m = send(m, key("down"))
	}
	text := screenText(m)
	if !strings.Contains(text, "› q Quit") || !strings.Contains(text, "more") {
		t.Fatalf("the last entry should be shown, selected, under a more line:\n%s", text)
	}
	lines, rows := m.menuLayout()
	for y, e := range rows {
		if y >= len(lines) || !strings.Contains(visible(lines[y]), m.menu.entries[e].label) {
			t.Fatalf("tap row %d is not on screen as %q", y, m.menu.entries[e].label)
		}
	}
}

func TestGetIsOfferedOnlyWithSomethingToShow(t *testing.T) {
	opt := testOptions(t, &fakeBackend{})
	opt.SDServer = "" // upscalers and LoRAs need sd-server
	opt.Download, opt.DownloadUpscaler = nil, nil
	opt.DownloadLoRA = func(context.Context, string, string, func(int64, int64)) (string, error) { return "", nil }
	m := send(newModel(opt), size)
	for _, it := range m.items {
		if it.kind == itemGet {
			t.Fatal("Get is offered with an empty list")
		}
	}
	m = send(m, key("g"))
	m.getView, m.items, m.cursor = true, nil, 0 // an empty list must not crash the keys
	send(m, key("down"), key("up"), key("enter"))
}

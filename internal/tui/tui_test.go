package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)

func visible(s string) string { return ansi.ReplaceAllString(s, "") }

func fixedState() *State {
	s := NewState()
	t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return t0 }
	return s
}

func TestStateWriteSplitsLines(t *testing.T) {
	s := NewState()
	s.Write([]byte("first\nsec"))
	s.Write([]byte("ond\r\n\n  \nthird"))
	if got := s.LastLogs(10); strings.Join(got, "|") != "first|second" {
		t.Fatalf("logs = %q", got)
	}
	s.Write([]byte("\n"))
	if got := s.LastLogs(1); got[0] != "third" {
		t.Fatalf("last log = %q", got)
	}
}

func TestStateLogsAreCapped(t *testing.T) {
	s := NewState()
	for i := 0; i < maxLogLines+50; i++ {
		s.Write([]byte("line\n"))
	}
	if n := len(s.LastLogs(1000)); n != maxLogLines {
		t.Fatalf("kept %d lines", n)
	}
}

func TestRequestSkipsHealthPolling(t *testing.T) {
	s := fixedState()
	s.Request("10.0.0.2", "GET", "/health", 200, time.Millisecond)
	s.Request("10.0.0.2", "GET", "/status", 200, time.Millisecond)
	s.Request("10.0.0.2", "GET", "/health", 503, time.Millisecond)
	s.Request("10.0.0.2", "POST", "/generate", 200, 2*time.Second)
	s.Request("::1", "POST", "/select", 200, time.Millisecond)
	snap := s.snapshot()
	if len(snap.requests) != 3 || !strings.Contains(snap.requests[2], "localhost") {
		t.Fatalf("loopback not shown as localhost: %q", snap.requests)
	}
	snap.requests = snap.requests[:2]
	if len(snap.requests) != 2 || !strings.Contains(snap.requests[1], "/generate") || !strings.Contains(snap.requests[1], "2.0s") {
		t.Fatalf("requests = %q", snap.requests)
	}
}

func testInfo() Info {
	return Info{Version: "v1", Engine: "sd-server", Model: "sdxs.gguf", ControlPort: 8808, GenPort: 8081,
		Addrs: []string{"192.168.1.20"}, LogPath: "/tmp/dreambridge.log"}
}

func TestRenderShowsAddressesProgressAndFitsScreen(t *testing.T) {
	s := fixedState()
	s.SetHealth(nil)
	s.ModelSelected("sdxs", 512, 512, nil)
	s.GenerateStart("a red fox", 512, 512, 20)
	s.GenerateProgress(10, 20)
	for i := 0; i < 100; i++ {
		s.Write([]byte("log line\n"))
	}
	lines := render(testInfo(), s.snapshot(), 60, 30)
	if len(lines) != 30 {
		t.Fatalf("got %d lines, want 30", len(lines))
	}
	text := ""
	for _, l := range lines {
		v := visible(l)
		if utf8.RuneCountInString(v) > 60 {
			t.Errorf("line wider than 60: %q", v)
		}
		text += v + "\n"
	}
	for _, want := range []string{"192.168.1.20", "control :8808", "generation :8081", "localhost",
		"● generating", "10/20", `"a red fox"`, "Client selected: sdxs 512x512", "Ctrl+C"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}

func TestRenderLocalOnlyHidesLANAddresses(t *testing.T) {
	info := testInfo()
	info.LocalOnly = true
	text := strings.Join(render(info, fixedState().snapshot(), 100, 30), "\n")
	if strings.Contains(text, "192.168.1.20") || !strings.Contains(text, "Local only") {
		t.Fatalf("local-only screen:\n%s", visible(text))
	}
}

func TestRenderLastResultAndErrors(t *testing.T) {
	s := fixedState()
	s.SetHealth(errors.New("no models loaded"))
	s.GenerateStart("x", 768, 512, 25)
	s.GenerateDone(5*time.Second, 300, nil)
	text := visible(strings.Join(render(testInfo(), s.snapshot(), 100, 30), "\n"))
	for _, want := range []string{"● not ready", "768x512, 25 steps, 5.0s", "first step 300ms", "1 done, 0 failed", "idle"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	s.GenerateStart("x", 64, 64, 1)
	s.GenerateDone(time.Second, 0, errors.New("boom"))
	text = visible(strings.Join(render(testInfo(), s.snapshot(), 100, 30), "\n"))
	if !strings.Contains(text, "failed: boom") || !strings.Contains(text, "1 done, 1 failed") {
		t.Errorf("error not shown:\n%s", text)
	}
}

func TestRenderTinyScreenDoesNotPanic(t *testing.T) {
	for _, size := range [][2]int{{0, 0}, {10, 5}, {20, 12}} {
		render(testInfo(), fixedState().snapshot(), size[0], size[1])
	}
}

func TestBar(t *testing.T) {
	if got := bar(5, 10, 10); got != "█████░░░░░" {
		t.Fatalf("bar = %q", got)
	}
	if got := bar(3, 0, 4); got != "░░░░" {
		t.Fatalf("bar with no total = %q", got)
	}
}

func modelsDir(t *testing.T) string {
	dir := t.TempDir()
	for _, name := range []string{"b.gguf", "a.safetensors", "notes.txt", "sub/c.ckpt"} {
		path := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte("x"), 0o644)
	}
	return dir
}

func TestFindModels(t *testing.T) {
	dir := modelsDir(t)
	got := FindModels([]string{dir, dir, filepath.Join(dir, "missing")})
	var names []string
	for _, m := range got {
		names = append(names, filepath.Base(m.Path))
	}
	if strings.Join(names, ",") != "a.safetensors,b.gguf,c.ckpt" {
		t.Fatalf("models = %v", names)
	}
}

func TestSetupChoices(t *testing.T) {
	dir := modelsDir(t)
	models := FindModels([]string{dir})
	modelFile := filepath.Join(dir, "b.gguf")
	cases := []struct {
		name, input, sdServer string
		want                  Choice
		wantErr               error
	}{
		{"default is first model", "\n", "sd-server", Choice{ModelPath: models[0].Path}, nil},
		{"number", "2\n", "sd-server", Choice{ModelPath: models[1].Path}, nil},
		{"invalid then fake", "9\nzzz\nf\n", "sd-server", Choice{Fake: true}, nil},
		{"path with quotes", "p\n\"" + modelFile + "\"\n", "sd-server", Choice{ModelPath: modelFile}, nil},
		{"bad path then retry", "p\n/no/such/file\n1\n", "sd-server", Choice{ModelPath: models[0].Path}, nil},
		{"no sd-server defaults to fake", "\n", "", Choice{Fake: true}, nil},
		{"no sd-server ignores numbers", "1\nf\n", "", Choice{Fake: true}, nil},
		{"quit", "q\n", "sd-server", Choice{}, ErrQuit},
		{"end of input", "", "sd-server", Choice{}, ErrQuit},
	}
	for _, c := range cases {
		var out strings.Builder
		got, err := RunSetup(strings.NewReader(c.input), &out, SetupOptions{SDServer: c.sdServer, ModelDirs: []string{dir}})
		if !errors.Is(err, c.wantErr) || got != c.want {
			t.Errorf("%s: got %+v, %v; want %+v, %v\n%s", c.name, got, err, c.want, c.wantErr, visible(out.String()))
		}
	}
}

func TestFindFile(t *testing.T) {
	dir := modelsDir(t)
	if got := FindFile([]string{filepath.Join(dir, "nope"), dir, filepath.Join(dir, "b.gguf")}); filepath.Base(got) != "b.gguf" {
		t.Fatalf("FindFile = %q", got)
	}
	if got := FindFile([]string{filepath.Join(dir, "nope")}); got != "" {
		t.Fatalf("FindFile = %q, want empty", got)
	}
}

// fakeDownload saves a small file into dir and records what it was asked for.
type fakeDownload struct {
	dir       string
	urls      []string
	fileNames []string
	err       error
}

func (f *fakeDownload) fn(_ context.Context, rawURL, fileName string, progress func(done, total int64)) (string, error) {
	f.urls, f.fileNames = append(f.urls, rawURL), append(f.fileNames, fileName)
	if f.err != nil {
		return "", f.err
	}
	progress(5, 10)
	progress(10, 10)
	name := fileName
	if name == "" {
		name = filepath.Base(rawURL)
	}
	path := filepath.Join(f.dir, name)
	return path, os.WriteFile(path, []byte("model"), 0o644)
}

func TestSetupDownloadFromCatalogThenSelect(t *testing.T) {
	models, downloads := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(models, "a-existing.gguf"), []byte("x"), 0o644)
	dl := &fakeDownload{dir: downloads}
	var out strings.Builder
	// d → catalog entry 1 → back in the main menu, Enter picks the new file.
	got, err := RunSetup(strings.NewReader("d\n1\n\n"), &out, SetupOptions{
		SDServer: "sd-server", ModelDirs: []string{models}, DownloadDir: downloads, Download: dl.fn,
	})
	want := filepath.Join(downloads, Catalog[0].File)
	if err != nil || got.ModelPath != want {
		t.Fatalf("got %+v, %v; want %s\n%s", got, err, want, visible(out.String()))
	}
	if dl.urls[0] != Catalog[0].URL || dl.fileNames[0] != Catalog[0].File {
		t.Fatalf("downloaded %v %v", dl.urls, dl.fileNames)
	}
	if text := visible(out.String()); !strings.Contains(text, "100%") || !strings.Contains(text, "Saved ") {
		t.Fatalf("no progress or saved message:\n%s", text)
	}
}

func TestSetupDownloadPastedLink(t *testing.T) {
	downloads := t.TempDir()
	dl := &fakeDownload{dir: downloads}
	var out strings.Builder
	got, err := RunSetup(strings.NewReader("d\nu\nhttps://example.com/m/cyber.safetensors\n\n"), &out, SetupOptions{
		SDServer: "sd-server", DownloadDir: downloads, Download: dl.fn,
	})
	if err != nil || filepath.Base(got.ModelPath) != "cyber.safetensors" || dl.fileNames[0] != "" {
		t.Fatalf("got %+v, %v, names %v\n%s", got, err, dl.fileNames, visible(out.String()))
	}
}

func TestSetupDownloadErrorReturnsToMenu(t *testing.T) {
	dl := &fakeDownload{dir: t.TempDir(), err: errors.New("HTTP 404")}
	var out strings.Builder
	got, err := RunSetup(strings.NewReader("d\n2\nf\n"), &out, SetupOptions{
		SDServer: "sd-server", DownloadDir: dl.dir, Download: dl.fn,
	})
	if err != nil || !got.Fake || !strings.Contains(visible(out.String()), "download failed: HTTP 404") {
		t.Fatalf("got %+v, %v\n%s", got, err, visible(out.String()))
	}
}

func TestSetupDefaultsToDownloadWhenNoModels(t *testing.T) {
	dl := &fakeDownload{dir: t.TempDir()}
	var out strings.Builder
	// Enter → "d" (the default with no models), then "b" back, then quit.
	_, err := RunSetup(strings.NewReader("\nb\nq\n"), &out, SetupOptions{
		SDServer: "sd-server", DownloadDir: dl.dir, Download: dl.fn,
	})
	text := visible(out.String())
	if !errors.Is(err, ErrQuit) || !strings.Contains(text, "Choose [d]") || !strings.Contains(text, "Download a model") {
		t.Fatalf("err %v\n%s", err, text)
	}
}

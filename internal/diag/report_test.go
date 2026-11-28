package diag

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRedact(t *testing.T) {
	home, _ := os.UserHomeDir()
	t.Setenv("HF_TOKEN", "hf_abcdefSECRET")
	in := strings.Join([]string{
		"GET https://civitai.com/api/download/models/1?token=abc123&type=Model",
		"GET https://cdn.example/f?X-Amz-Credential=AKIA555&X-Amz-Signature=deadbeef&X-Amz-Expires=300",
		"oauth access_token=at-777 client_secret: cs-888",
		`{"api_key": "sk-live-999", "password": "correct horse battery"}`,
		"Authorization: Bearer xyz789",
		"used hf_abcdefSECRET from the environment",
		"model " + filepath.Join(home, "models", "m.gguf"),
		`time=12:00 msg=x path="` + strings.ReplaceAll(filepath.Join(home, "m.gguf"), `\`, `\\`) + `"`,
		"[D] prompt: a photo of my neighbour's house",
		`time=12:00 msg=generate negative_prompt="blurry hands"`,
	}, "\n")
	out := Redact(in)
	for _, secret := range []string{"abc123", "AKIA555", "deadbeef", "at-777", "cs-888", "sk-live-999", "horse battery",
		"xyz789", "hf_abcdefSECRET", home + string(filepath.Separator), "neighbour", "blurry hands"} {
		if strings.Contains(out, secret) {
			t.Errorf("%q not masked in:\n%s", secret, out)
		}
	}
	for _, keep := range []string{"type=Model", "X-Amz-Expires=300", filepath.Join("~", "models", "m.gguf"), "prompt: [removed]"} {
		if !strings.Contains(out, keep) {
			t.Errorf("%q missing; redacted too much:\n%s", keep, out)
		}
	}
}

func TestWriteReport(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "run.log")
	var log strings.Builder
	for i := 1; i <= 250; i++ {
		fmt.Fprintf(&log, "line %d\n", i)
	}
	log.WriteString("last line token=hunter2\n")
	os.WriteFile(logPath, []byte(log.String()), 0o644)
	prevPath := filepath.Join(dir, "crashed.log")
	os.WriteFile(prevPath, []byte("generation progress id=r3 step=5 total=20\n"), 0o644)

	path, err := WriteReport(context.Background(), dir, ReportInput{
		Version:     "v-test",
		Sections:    []Section{{Title: "Model", Lines: []string{"file: m.gguf"}}},
		Failures:    []Failure{{Time: time.Now(), Kind: KindCrash, Error: "sd-server exited: signal: killed", Hint: "killed", Output: []string{"loading"}}},
		LogPath:     logPath,
		PrevLogPath: prevPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	text := string(data)
	for _, want := range []string{"version v-test", "== System ==", "os: ", "== sd-server ==", "not found",
		"== Model ==", "file: m.gguf", "crash: sd-server exited: signal: killed", "likely cause: killed", "| loading",
		"== Last log lines", "last line token=***", "== Previous run's last log lines", "step=5 total=20"} {
		if !strings.Contains(text, want) {
			t.Errorf("report missing %q", want)
		}
	}
	if strings.Contains(text, "hunter2") {
		t.Error("token in the report")
	}
	// 251 lines in the file; the last 200 are lines 52..250 and the token line.
	if !strings.Contains(text, "\nline 52\n") || strings.Contains(text, "\nline 51\n") || !strings.Contains(text, "\nline 250\n") {
		t.Error("the report does not hold exactly the last 200 log lines")
	}
}

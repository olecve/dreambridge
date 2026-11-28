package diag

import (
	"context"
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
		`{"api_key": "sk-live-999"}`,
		"Authorization: Bearer xyz789",
		"used hf_abcdefSECRET from the environment",
		"model " + filepath.Join(home, "models", "m.gguf"),
	}, "\n")
	out := Redact(in)
	for _, secret := range []string{"abc123", "sk-live-999", "xyz789", "hf_abcdefSECRET", home + string(filepath.Separator)} {
		if strings.Contains(out, secret) {
			t.Errorf("%q not masked in:\n%s", secret, out)
		}
	}
	if !strings.Contains(out, "type=Model") || !strings.Contains(out, filepath.Join("~", "models", "m.gguf")) {
		t.Errorf("redacted too much:\n%s", out)
	}
}

func TestWriteReport(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "run.log")
	var log strings.Builder
	for i := 0; i < 250; i++ {
		log.WriteString("line\n")
	}
	log.WriteString("last line token=hunter2\n")
	os.WriteFile(logPath, []byte(log.String()), 0o644)

	path, err := WriteReport(context.Background(), dir, ReportInput{
		Version:  "v-test",
		Sections: []Section{{Title: "Model", Lines: []string{"file: m.gguf"}}},
		Failures: []Failure{{Time: time.Now(), Kind: KindCrash, Error: "sd-server exited: signal: killed", Hint: "killed", Output: []string{"loading"}}},
		LogPath:  logPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	text := string(data)
	for _, want := range []string{"version v-test", "== System ==", "os: ", "== sd-server ==", "not found",
		"== Model ==", "file: m.gguf", "crash: sd-server exited: signal: killed", "likely cause: killed", "| loading",
		"== Last log lines", "last line token=***"} {
		if !strings.Contains(text, want) {
			t.Errorf("report missing %q", want)
		}
	}
	if strings.Contains(text, "hunter2") {
		t.Error("token in the report")
	}
	if n := strings.Count(text, "\nline\n"); n > 200 {
		t.Errorf("%d log lines, want at most 200", n)
	}
}

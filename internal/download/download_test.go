package download

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNormalize(t *testing.T) {
	cases := map[string]string{
		"https://huggingface.co/org/repo/blob/main/model.safetensors":           "https://huggingface.co/org/repo/resolve/main/model.safetensors",
		"  https://huggingface.co/org/repo/resolve/main/m.gguf?download=true ":  "https://huggingface.co/org/repo/resolve/main/m.gguf?download=true",
		"https://civitai.com/models/15003/cyberrealistic?modelVersionId=537505": "https://civitai.com/api/download/models/537505",
		"https://civitai.com/api/download/models/537505?type=Model":             "https://civitai.com/api/download/models/537505?type=Model",
		`"https://example.com/files/m.ckpt"`:                                    "https://example.com/files/m.ckpt",
	}
	for in, want := range cases {
		got, err := Normalize(in)
		if err != nil || got != want {
			t.Errorf("Normalize(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := Normalize("https://civitai.com/models/15003/cyberrealistic"); !errors.Is(err, ErrCivitaiVersion) {
		t.Errorf("civitai page without version: err = %v", err)
	}
	for _, bad := range []string{"", "not a link", "ftp://x/y.gguf", "C:\\models\\m.gguf"} {
		if _, err := Normalize(bad); err == nil {
			t.Errorf("Normalize(%q) should fail", bad)
		}
	}
}

// fileServer serves body, honoring Range unless noRange is set.
func fileServer(t *testing.T, body string, header map[string]string, noRange bool) (*httptest.Server, *atomic.Int32) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		for k, v := range header {
			w.Header().Set(k, v)
		}
		data := body
		if rng := r.Header.Get("Range"); rng != "" && !noRange {
			start, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rng, "bytes="), "-"))
			if start >= len(body) {
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			data = body[start:]
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(body)-1, len(body)))
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		}
		w.Write([]byte(data))
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func TestFetchNameFromURLAndProgress(t *testing.T) {
	srv, _ := fileServer(t, "model-bytes", nil, false)
	dir := t.TempDir()
	var last [2]int64
	path, err := (&Downloader{}).Fetch(context.Background(), Request{URL: srv.URL + "/repo/m.gguf", Dir: dir},
		func(done, total int64) { last = [2]int64{done, total} })
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "m.gguf" || last != [2]int64{11, 11} {
		t.Fatalf("path %s, last progress %v", path, last)
	}
	if b, _ := os.ReadFile(path); string(b) != "model-bytes" {
		t.Fatalf("content %q", b)
	}
	if _, err := os.Stat(path + ".part"); !os.IsNotExist(err) {
		t.Fatal(".part file left behind")
	}
}

func TestFetchNameFromContentDisposition(t *testing.T) {
	srv, _ := fileServer(t, "x", map[string]string{"Content-Disposition": `attachment; filename="cyberRealistic_v9.safetensors"`}, false)
	path, err := (&Downloader{}).Fetch(context.Background(), Request{URL: srv.URL + "/api/download/models/1", Dir: t.TempDir()}, nil)
	if err != nil || filepath.Base(path) != "cyberRealistic_v9.safetensors" {
		t.Fatalf("path %q, err %v", path, err)
	}
}

func TestFetchResumesPartialFile(t *testing.T) {
	srv, _ := fileServer(t, "0123456789", nil, false)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "m.gguf.part"), []byte("01234"), 0o644)
	path, err := (&Downloader{}).Fetch(context.Background(), Request{URL: srv.URL + "/m.gguf", Dir: dir, FileName: "m.gguf"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "0123456789" {
		t.Fatalf("resumed content %q", b)
	}
}

func TestFetchRestartsWhenServerIgnoresRange(t *testing.T) {
	srv, _ := fileServer(t, "0123456789", nil, true)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "m.gguf.part"), []byte("XXXXX"), 0o644)
	path, err := (&Downloader{}).Fetch(context.Background(), Request{URL: srv.URL + "/m.gguf", Dir: dir, FileName: "m.gguf"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "0123456789" {
		t.Fatalf("content %q, want a fresh download", b)
	}
}

func TestFetchSkipsExistingFile(t *testing.T) {
	srv, hits := fileServer(t, "new", nil, false)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "m.gguf"), []byte("old"), 0o644)
	path, err := (&Downloader{}).Fetch(context.Background(), Request{URL: srv.URL + "/m.gguf", Dir: dir, FileName: "m.gguf"}, nil)
	if err != nil || hits.Load() != 0 {
		t.Fatalf("err %v, server hits %d", err, hits.Load())
	}
	if b, _ := os.ReadFile(path); string(b) != "old" {
		t.Fatal("existing file was replaced")
	}
}

func TestFetchRejectsWebPagesAndOtherFiles(t *testing.T) {
	html, _ := fileServer(t, "<html>login</html>", map[string]string{"Content-Type": "text/html; charset=utf-8"}, false)
	if _, err := (&Downloader{}).Fetch(context.Background(), Request{URL: html.URL + "/m.gguf", Dir: t.TempDir()}, nil); !errors.Is(err, ErrWebPage) {
		t.Errorf("web page: err = %v", err)
	}
	zip, _ := fileServer(t, "PK", nil, false)
	if _, err := (&Downloader{}).Fetch(context.Background(), Request{URL: zip.URL + "/archive.zip", Dir: t.TempDir()}, nil); !errors.Is(err, ErrNotModel) {
		t.Errorf("zip: err = %v", err)
	}
	if _, err := (&Downloader{}).Fetch(context.Background(), Request{URL: zip.URL, Dir: t.TempDir(), FileName: "../evil.gguf"}, nil); err == nil {
		t.Error("path traversal in file name should fail")
	}
}

func TestFetchSendsTokenAndReportsLoginErrors(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")
	d := &Downloader{Tokens: map[string]string{host: "secret"}}
	_, err := d.Fetch(context.Background(), Request{URL: srv.URL + "/m.gguf", Dir: t.TempDir()}, nil)
	if err == nil || !strings.Contains(err.Error(), "needs a login") || gotAuth != "Bearer secret" {
		t.Fatalf("err %v, auth %q", err, gotAuth)
	}
}

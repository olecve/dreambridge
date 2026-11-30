package download

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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

// fileOpts configures fileServerOpts. shift moves the start of every 206
// response, to imitate a broken server.
type fileOpts struct {
	header  map[string]string
	noRange bool
	shift   int
	etag    string
}

// fileServer serves body with an ETag, honoring Range and If-Range unless
// noRange is set.
func fileServer(t *testing.T, body string, header map[string]string, noRange bool) (*httptest.Server, *atomic.Int32) {
	return fileServerOpts(t, body, fileOpts{header: header, noRange: noRange, etag: `"v1"`}, nil)
}

// fileServerOpts is fileServer with options; ranges, if set, collects the
// Range header of every request.
func fileServerOpts(t *testing.T, body string, o fileOpts, ranges *[]string) (*httptest.Server, *atomic.Int32) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		for k, v := range o.header {
			w.Header().Set(k, v)
		}
		if o.etag != "" {
			w.Header().Set("ETag", o.etag)
		}
		rng := r.Header.Get("Range")
		if ranges != nil {
			*ranges = append(*ranges, rng)
		}
		if ir := r.Header.Get("If-Range"); ir != "" && ir != o.etag {
			rng = "" // the file changed: send all of it
		}
		data := body
		if rng != "" && !o.noRange {
			start, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rng, "bytes="), "-"))
			if start >= len(body) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(body)))
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			start += o.shift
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

// partial writes a partial download and its record (when rawURL is set), as
// an interrupted download leaves them.
func partial(t *testing.T, dir, name, content, rawURL, etag string) {
	t.Helper()
	os.WriteFile(filepath.Join(dir, name+".part"), []byte(content), 0o644)
	if rawURL != "" {
		writeMeta(filepath.Join(dir, name), partMeta{URLHash: hashURL(rawURL), ETag: etag})
	}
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
	var ranges []string
	srv, _ := fileServerOpts(t, "0123456789", fileOpts{etag: `"v1"`}, &ranges)
	dir := t.TempDir()
	link := srv.URL + "/m.gguf"
	partial(t, dir, "m.gguf", "01234", link, `"v1"`)
	path, err := (&Downloader{}).Fetch(context.Background(), Request{URL: link, Dir: dir, FileName: "m.gguf"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "0123456789" || ranges[0] != "bytes=5-" {
		t.Fatalf("resumed content %q, ranges %v", b, ranges)
	}
	if _, err := os.Stat(path + ".part.json"); !os.IsNotExist(err) {
		t.Fatal("record left behind")
	}
}

func TestFetchRestartsWhenFileChanged(t *testing.T) {
	srv, _ := fileServerOpts(t, "ABCDEFGHIJ", fileOpts{etag: `"v2"`}, nil)
	dir := t.TempDir()
	link := srv.URL + "/m.gguf"
	partial(t, dir, "m.gguf", "01234", link, `"v1"`) // started with an older file
	path, err := (&Downloader{}).Fetch(context.Background(), Request{URL: link, Dir: dir, FileName: "m.gguf"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "ABCDEFGHIJ" {
		t.Fatalf("content %q, want the new file, not a mix", b)
	}
}

func TestFetchRestartsWithoutRecordOrFromAnotherLink(t *testing.T) {
	for name, link := range map[string]string{"no record": "", "other link": "https://elsewhere/m.gguf"} {
		var ranges []string
		srv, _ := fileServerOpts(t, "0123456789", fileOpts{etag: `"v1"`}, &ranges)
		dir := t.TempDir()
		partial(t, dir, "m.gguf", "XXXXX", link, `"v1"`)
		path, err := (&Downloader{}).Fetch(context.Background(), Request{URL: srv.URL + "/m.gguf", Dir: dir, FileName: "m.gguf"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(path); string(b) != "0123456789" || ranges[0] != "" {
			t.Fatalf("%s: content %q, ranges %v; want a fresh download", name, b, ranges)
		}
	}
}

func TestFetchRestartsWhenServerIgnoresRange(t *testing.T) {
	srv, _ := fileServer(t, "0123456789", nil, true)
	dir := t.TempDir()
	link := srv.URL + "/m.gguf"
	partial(t, dir, "m.gguf", "XXXXX", link, `"v1"`)
	path, err := (&Downloader{}).Fetch(context.Background(), Request{URL: link, Dir: dir, FileName: "m.gguf"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "0123456789" {
		t.Fatalf("content %q, want a fresh download", b)
	}
}

func TestFetchRejectsWrongResumeOffset(t *testing.T) {
	srv, _ := fileServerOpts(t, "0123456789", fileOpts{etag: `"v1"`, shift: 2}, nil)
	dir := t.TempDir()
	link := srv.URL + "/m.gguf"
	partial(t, dir, "m.gguf", "01234", link, `"v1"`)
	_, err := (&Downloader{}).Fetch(context.Background(), Request{URL: link, Dir: dir, FileName: "m.gguf"}, nil)
	if err == nil || !strings.Contains(err.Error(), "does not continue") {
		t.Fatalf("err = %v", err)
	}
	for _, f := range []string{"m.gguf", "m.gguf.part"} {
		if _, err := os.Stat(filepath.Join(dir, f)); !os.IsNotExist(err) {
			t.Fatalf("%s exists after a resume at the wrong offset", f)
		}
	}
}

func TestFetchRangeNotSatisfiable(t *testing.T) {
	srv, _ := fileServerOpts(t, "0123456789", fileOpts{etag: `"v1"`}, nil)
	link := srv.URL + "/m.gguf"

	// The partial file is already complete: finish it.
	dir := t.TempDir()
	partial(t, dir, "m.gguf", "0123456789", link, `"v1"`)
	path, err := (&Downloader{}).Fetch(context.Background(), Request{URL: link, Dir: dir, FileName: "m.gguf"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "0123456789" {
		t.Fatalf("content %q", b)
	}

	// The partial file is longer than the file: delete it, do not publish.
	dir = t.TempDir()
	partial(t, dir, "m.gguf", "0123456789EXTRA", link, `"v1"`)
	if _, err := (&Downloader{}).Fetch(context.Background(), Request{URL: link, Dir: dir, FileName: "m.gguf"}, nil); err == nil {
		t.Fatal("expected an error")
	}
	for _, f := range []string{"m.gguf", "m.gguf.part"} {
		if _, err := os.Stat(filepath.Join(dir, f)); !os.IsNotExist(err) {
			t.Fatalf("%s exists after a mismatched 416", f)
		}
	}
}

func TestFetchPastedLinkResumes(t *testing.T) {
	var ranges []string
	srv, _ := fileServerOpts(t, "0123456789", fileOpts{etag: `"v1"`}, &ranges)
	dir := t.TempDir()
	link := srv.URL + "/models/m.gguf"
	partial(t, dir, "m.gguf", "01234", link, `"v1"`)
	// No FileName: the name comes from the first response.
	path, err := (&Downloader{}).Fetch(context.Background(), Request{URL: link, Dir: dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "0123456789" || len(ranges) != 2 || ranges[1] != "bytes=5-" {
		t.Fatalf("content %q, ranges %v; want a second, resuming request", b, ranges)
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

// rawServer answers every request with fixed headers and body, to imitate
// servers that break the range rules.
func rawServer(t *testing.T, status int, header map[string]string, body string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchRejectsShortOrForeignPieces(t *testing.T) {
	cases := map[string]struct {
		header map[string]string
		body   string
	}{
		// Continues at the right byte but stops at 200 of 1000.
		"short piece": {map[string]string{"Content-Range": "bytes 5-9/1000", "ETag": `"v1"`}, "56789"},
		// The right piece, from another version of the file.
		"other version": {map[string]string{"Content-Range": "bytes 5-9/10", "ETag": `"v2"`}, "56789"},
	}
	for name, c := range cases {
		srv := rawServer(t, http.StatusPartialContent, c.header, c.body)
		dir := t.TempDir()
		link := srv.URL + "/m.gguf"
		partial(t, dir, "m.gguf", "01234", link, `"v1"`)
		_, err := (&Downloader{}).Fetch(context.Background(), Request{URL: link, Dir: dir, FileName: "m.gguf"}, nil)
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := os.Stat(filepath.Join(dir, "m.gguf")); !os.IsNotExist(err) {
			t.Errorf("%s: a broken file was published", name)
		}
	}
}

func TestFetchRangeNotSatisfiableFromAnotherVersion(t *testing.T) {
	srv := rawServer(t, http.StatusRequestedRangeNotSatisfiable, map[string]string{"Content-Range": "bytes */10", "ETag": `"v2"`}, "")
	dir := t.TempDir()
	link := srv.URL + "/m.gguf"
	partial(t, dir, "m.gguf", "0123456789", link, `"v1"`) // same size, older version
	if _, err := (&Downloader{}).Fetch(context.Background(), Request{URL: link, Dir: dir, FileName: "m.gguf"}, nil); err == nil {
		t.Fatal("a same-size partial file of another version was published")
	}
	if _, err := os.Stat(filepath.Join(dir, "m.gguf")); !os.IsNotExist(err) {
		t.Fatal("published")
	}
}

func TestFreshDownloadDropsTheOldRecordBeforeReplacing(t *testing.T) {
	// The server has version v2; the partial file and record are from v1.
	// While v2's body arrives, the record on disk must be v2's or absent,
	// never v1's next to v2's bytes.
	release := make(chan struct{})
	var recordDuring partMeta
	var recordSeen bool
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v2"`)
		w.Header().Set("Content-Length", "10")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ABCDE"))
		w.(http.Flusher).Flush()
		<-release
		w.Write([]byte("FGHIJ"))
	}))
	defer srv.Close()
	link := srv.URL + "/m.gguf"
	partial(t, dir, "m.gguf", "01234", link, `"v1"`)

	done := make(chan error, 1)
	go func() {
		_, err := (&Downloader{}).Fetch(context.Background(), Request{URL: link, Dir: dir, FileName: "m.gguf"}, nil)
		done <- err
	}()
	time.Sleep(200 * time.Millisecond)
	if data, err := os.ReadFile(filepath.Join(dir, "m.gguf.part.json")); err == nil {
		recordSeen = true
		json.Unmarshal(data, &recordDuring)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if recordSeen && recordDuring.ETag != `"v2"` {
		t.Fatalf("while v2 downloaded, the record said %q", recordDuring.ETag)
	}
}

func TestRecordKeepsNoLinkAndIsPrivate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Length", "10")
		w.Write([]byte("01234")) // stops early, leaving a partial download
	}))
	defer srv.Close()
	dir := t.TempDir()
	link := srv.URL + "/m.gguf?token=SECRET123"
	(&Downloader{Retries: -1}).Fetch(context.Background(), Request{URL: link, Dir: dir, FileName: "m.gguf"}, nil) // keep the partial file
	rec := filepath.Join(dir, "m.gguf.part.json")
	data, err := os.ReadFile(rec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "SECRET123") || strings.Contains(string(data), srv.URL) {
		t.Fatalf("the record stores the link: %s", data)
	}
	if st, _ := os.Stat(rec); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("record mode %v, want 0600", st.Mode().Perm())
	}
}

func TestResumeSendsIfRangeWithTheValidator(t *testing.T) {
	var gotRange, gotIfRange string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRange, gotIfRange = r.Header.Get("Range"), r.Header.Get("If-Range")
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Range", "bytes 5-9/10")
		w.Header().Set("Content-Length", "5")
		w.WriteHeader(http.StatusPartialContent)
		w.Write([]byte("56789"))
	}))
	defer srv.Close()
	dir := t.TempDir()
	link := srv.URL + "/m.gguf"
	partial(t, dir, "m.gguf", "01234", link, `"v1"`)
	if _, err := (&Downloader{}).Fetch(context.Background(), Request{URL: link, Dir: dir, FileName: "m.gguf"}, nil); err != nil {
		t.Fatal(err)
	}
	if gotRange != "bytes=5-" || gotIfRange != `"v1"` {
		t.Fatalf("Range %q, If-Range %q; want bytes=5- and the stored ETag", gotRange, gotIfRange)
	}
}

func TestFetchUpscalerFiles(t *testing.T) {
	srv, _ := fileServer(t, "esrgan-weights", nil, false)
	dir := t.TempDir()
	// The picker's upscaler downloads are .pth files, which are not models.
	if _, err := (&Downloader{}).Fetch(context.Background(), Request{URL: srv.URL + "/RealESRGAN_x4plus.pth", Dir: dir, FileName: "RealESRGAN_x4plus.pth"}, nil); !errors.Is(err, ErrNotModel) {
		t.Fatalf("a .pth model download: %v", err)
	}
	path, err := (&Downloader{}).Fetch(context.Background(), Request{URL: srv.URL + "/RealESRGAN_x4plus.pth", Dir: dir, FileName: "RealESRGAN_x4plus.pth", Kind: KindUpscaler}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "esrgan-weights" {
		t.Fatalf("content %q", b)
	}
	// A name from the link is checked the same way.
	if _, err := (&Downloader{}).Fetch(context.Background(), Request{URL: srv.URL + "/x/4x-UltraSharp.pth", Dir: dir, Kind: KindUpscaler}, nil); err != nil {
		t.Fatalf("upscaler name from the link: %v", err)
	}
	if _, err := (&Downloader{}).Fetch(context.Background(), Request{URL: srv.URL + "/notes.txt", Dir: dir, Kind: KindUpscaler}, nil); !errors.Is(err, ErrNotUpscaler) {
		t.Fatalf("a .txt upscaler: %v", err)
	}
}

func TestFetchLoRAFiles(t *testing.T) {
	srv, _ := fileServer(t, "lora-weights", nil, false)
	dir := t.TempDir()
	if _, err := (&Downloader{}).Fetch(context.Background(), Request{URL: srv.URL + "/pixel-art-xl.safetensors", Dir: dir, Kind: KindLoRA}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Downloader{}).Fetch(context.Background(), Request{URL: srv.URL + "/x.pth", Dir: dir, Kind: KindLoRA}, nil); !errors.Is(err, ErrNotLoRA) {
		t.Fatalf("a .pth LoRA: %v", err)
	}
}

// flakyServer serves body; its first response stops halfway, either cut
// off or stalled until the client gives up, as flaky Wi-Fi does. Later
// requests resume with a range.
func flakyServer(t *testing.T, body string, stall bool) (*httptest.Server, *atomic.Int32) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		w.Header().Set("ETag", `"v1"`)
		if rng := r.Header.Get("Range"); rng != "" {
			start, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rng, "bytes="), "-"))
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(body)-1, len(body)))
			w.Header().Set("Content-Length", strconv.Itoa(len(body)-start))
			w.WriteHeader(http.StatusPartialContent)
			w.Write([]byte(body[start:]))
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.Write([]byte(body[:len(body)/2]))
		w.(http.Flusher).Flush()
		if n == 1 && stall {
			<-r.Context().Done() // no more data, no error: the client must notice
		}
		// otherwise the handler returns early: the connection is cut short
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func TestFetchResumesByItselfAfterADrop(t *testing.T) {
	for _, stall := range []bool{false, true} {
		body := strings.Repeat("model-bytes-", 1000)
		srv, hits := flakyServer(t, body, stall)
		dir := t.TempDir()
		var statuses []string
		ctx := WithStatus(context.Background(), func(s string) { statuses = append(statuses, s) })
		d := &Downloader{StallTimeout: 300 * time.Millisecond, RetryWait: func(int) time.Duration { return time.Millisecond }}
		path, err := d.Fetch(ctx, Request{URL: srv.URL + "/m.gguf", Dir: dir}, nil)
		if err != nil {
			t.Fatalf("stall %v: %v", stall, err)
		}
		if data, _ := os.ReadFile(path); string(data) != body {
			t.Fatalf("stall %v: got %d of %d bytes", stall, len(data), len(body))
		}
		if hits.Load() != 2 || len(statuses) == 0 || !strings.Contains(statuses[0], "connection") {
			t.Fatalf("stall %v: %d requests, statuses %q", stall, hits.Load(), statuses)
		}
		if stall && !strings.Contains(statuses[0], "stalled") {
			t.Fatalf("a stall should say so: %q", statuses[0])
		}
	}
}

func TestFetchDoesNotRetryAMissingFile(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.NotFound(w, r)
	}))
	defer srv.Close()
	d := &Downloader{RetryWait: func(int) time.Duration { return time.Millisecond }}
	if _, err := d.Fetch(context.Background(), Request{URL: srv.URL + "/m.gguf", Dir: t.TempDir()}, nil); err == nil || hits.Load() != 1 {
		t.Fatalf("err %v after %d requests: a 404 is final", err, hits.Load())
	}
}

func TestFetchGivesUpAfterTheRetries(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	d := &Downloader{Retries: 3, RetryWait: func(int) time.Duration { return time.Millisecond }}
	_, err := d.Fetch(context.Background(), Request{URL: srv.URL + "/m.gguf", Dir: t.TempDir()}, nil)
	if err == nil || !strings.Contains(err.Error(), "503") || hits.Load() != 4 {
		t.Fatalf("err %v after %d requests, want 1 + 3 retries", err, hits.Load())
	}
}

func TestFetchRetriesAServerThatNeverAnswers(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			<-r.Context().Done() // connected, but no headers ever
			return
		}
		w.Write([]byte("model-bytes"))
	}))
	defer srv.Close()
	d := &Downloader{StallTimeout: 200 * time.Millisecond, RetryWait: func(int) time.Duration { return time.Millisecond }}
	path, err := d.Fetch(context.Background(), Request{URL: srv.URL + "/m.gguf", Dir: t.TempDir()}, nil)
	if err != nil || hits.Load() != 2 {
		t.Fatalf("err %v after %d requests", err, hits.Load())
	}
	if data, _ := os.ReadFile(path); string(data) != "model-bytes" {
		t.Fatalf("content %q", data)
	}
}

// fullDisk fails every write, like a disk with no space left.
type fullDisk struct{}

func (fullDisk) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

func TestADiskErrorIsNotRetried(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte("model-bytes"))
	}))
	defer srv.Close()
	d := &Downloader{RetryWait: func(int) time.Duration { return time.Millisecond }, wrapFile: func(io.Writer) io.Writer { return fullDisk{} }}
	_, err := d.Fetch(context.Background(), Request{URL: srv.URL + "/m.gguf", Dir: t.TempDir()}, nil)
	if err == nil || !strings.Contains(err.Error(), "cannot save the download: no space left") || hits.Load() != 1 {
		t.Fatalf("err %v after %d requests: a disk error is final", err, hits.Load())
	}
}

func TestARetryChecksALearnedNameAgain(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Header().Set("Content-Disposition", `attachment; filename="model.gguf"`)
			w.Header().Set("Content-Length", "20")
			w.Write([]byte("0123456789")) // cut short
			return
		}
		// The retry ignores the range and sends another file in full.
		w.Header().Set("Content-Disposition", `attachment; filename="archive.zip"`)
		w.Write([]byte("PK zip bytes"))
	}))
	defer srv.Close()
	dir := t.TempDir()
	d := &Downloader{RetryWait: func(int) time.Duration { return time.Millisecond }}
	_, err := d.Fetch(context.Background(), Request{URL: srv.URL + "/dl?id=1", Dir: dir}, nil)
	if err == nil || !strings.Contains(err.Error(), "the link now gives another file (archive.zip instead of model.gguf)") {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "model.gguf")); err == nil {
		t.Fatal("another file was saved as model.gguf")
	}
}

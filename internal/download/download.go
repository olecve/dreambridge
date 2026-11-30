// Package download fetches model files over HTTP, with resume and progress.
// It also turns common page links (Hugging Face "blob" pages, Civitai model
// pages) into direct download links.
package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// ModelExts are the file types sd-server loads.
var ModelExts = map[string]bool{".gguf": true, ".safetensors": true, ".ckpt": true}

// LoRAExts are the LoRA file types sd-server loads.
var LoRAExts = map[string]bool{".safetensors": true, ".gguf": true, ".ckpt": true, ".sft": true}

// UpscalerExts are the upscaler (ESRGAN) file types sd-server loads.
var UpscalerExts = map[string]bool{".pth": true, ".safetensors": true, ".gguf": true}

var (
	// ErrWebPage means the link returned a web page, for example a login page,
	// instead of a file.
	ErrWebPage = errors.New("the link returned a web page, not a file: copy the direct download link")
	// ErrNotModel means the file is not a model type sd-server loads.
	ErrNotModel = errors.New("not a model file (.gguf, .safetensors or .ckpt)")
	// ErrNotUpscaler means the file is not an upscaler type sd-server loads.
	ErrNotUpscaler = errors.New("not an upscaler file (.pth, .safetensors or .gguf)")
	// ErrNotLoRA means the file is not a LoRA type sd-server loads.
	ErrNotLoRA = errors.New("not a LoRA file (.safetensors, .gguf, .ckpt or .sft)")
	// ErrCivitaiVersion means a Civitai model page link has no version.
	ErrCivitaiVersion = errors.New("this Civitai link has no version: open the version you want and copy its download link, or a link with ?modelVersionId=")
)

// Normalize turns a pasted link into a direct download link:
//   - Hugging Face ".../blob/main/file" becomes ".../resolve/main/file".
//   - Civitai "civitai.com/models/123?modelVersionId=456" becomes
//     "civitai.com/api/download/models/456".
//
// Other links are returned unchanged.
func Normalize(raw string) (string, error) {
	raw = strings.Trim(strings.TrimSpace(raw), `"'<>`)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("not a web link: %q", raw)
	}
	host := strings.TrimPrefix(strings.ToLower(u.Host), "www.")
	switch {
	case host == "huggingface.co" || host == "hf.co":
		if parts := strings.Split(u.Path, "/"); len(parts) > 4 && parts[3] == "blob" {
			parts[3] = "resolve"
			u.Path = strings.Join(parts, "/")
			u.RawQuery = ""
		}
	case host == "civitai.com":
		if strings.HasPrefix(u.Path, "/api/download/") {
			break
		}
		if strings.HasPrefix(u.Path, "/models/") {
			v := u.Query().Get("modelVersionId")
			if v == "" {
				return "", ErrCivitaiVersion
			}
			if _, err := strconv.Atoi(v); err != nil {
				return "", fmt.Errorf("bad modelVersionId %q", v)
			}
			return "https://civitai.com/api/download/models/" + v, nil
		}
	}
	return u.String(), nil
}

// Request is one download.
type Request struct {
	URL string
	Dir string
	// FileName overrides the name from the server or the link.
	FileName string
	// Kind is the type of file expected: a model (the zero value), an
	// upscaler (UpscalerExts) or a LoRA (LoRAExts).
	Kind Kind

	// inferred is set when FileName came from the server, not the caller,
	// so a retry that starts over checks the server's name again.
	inferred bool
}

// Kind is the type of file a download must be.
type Kind int

const (
	KindModel Kind = iota
	KindUpscaler
	KindLoRA
)

// Progress reports downloaded and total bytes. total is -1 when unknown.
type Progress func(done, total int64)

// Downloader fetches files.
type Downloader struct {
	Client *http.Client
	// Tokens for sites that need a login, by host: "huggingface.co", "civitai.com".
	Tokens map[string]string
	// StallTimeout drops a connection that sends no data for this long, so
	// the download resumes instead of waiting forever (flaky Wi-Fi often
	// stalls without an error). 0 means DefaultStallTimeout.
	StallTimeout time.Duration
	// Retries is how often a dropped or stalled download resumes by itself
	// before it fails. 0 means DefaultRetries; -1 turns retrying off.
	Retries int
	// RetryWait is the pause before retry n (1, 2, ...); nil doubles from 2
	// seconds up to 30. Tests shorten it.
	RetryWait func(n int) time.Duration

	// wrapFile, if set, wraps the file being written; tests make it fail.
	wrapFile func(io.Writer) io.Writer
}

const (
	DefaultStallTimeout = 30 * time.Second
	DefaultRetries      = 5
)

// retryable marks an error after which resuming may work: the connection
// dropped or stalled, or the server had a passing problem.
type retryable struct {
	err   error
	after time.Duration // the wait the server asked for (Retry-After), if any
}

// maxRetryAfter is the longest wait a server may ask for before the
// download stops and says to try again later instead.
const maxRetryAfter = 5 * time.Minute

// errStalled is a connection that sent no data for the stall timeout.
var errStalled = errors.New("download stalled")

func (r retryable) Error() string { return r.err.Error() }
func (r retryable) Unwrap() error { return r.err }

type statusKey struct{}

// WithStatus returns a context whose downloads report what they do, like
// "connection lost, resuming (2/5)", to status.
func WithStatus(ctx context.Context, status func(string)) context.Context {
	return context.WithValue(ctx, statusKey{}, status)
}

// ReportStatus reports a download's status to the function WithStatus put
// in ctx, if any.
func ReportStatus(ctx context.Context, s string) { statusFrom(ctx)(s) }

func statusFrom(ctx context.Context) func(string) {
	if f, ok := ctx.Value(statusKey{}).(func(string)); ok && f != nil {
		return f
	}
	return func(string) {}
}

// TokensFromEnv reads HF_TOKEN and CIVITAI_TOKEN.
func TokensFromEnv() map[string]string {
	t := map[string]string{}
	if v := os.Getenv("HF_TOKEN"); v != "" {
		t["huggingface.co"] = v
	}
	if v := os.Getenv("CIVITAI_TOKEN"); v != "" {
		t["civitai.com"] = v
	}
	return t
}

// Fetch downloads req.URL into req.Dir and returns the file's path.
// It writes to "<name>.part" first and renames when complete, so an
// interrupted download resumes on the next call. A file that already exists
// is not downloaded again.
//
// Resuming is guarded: "<name>.part.json" records the link and the server's
// validator (ETag or Last-Modified), the resumed request uses If-Range so a
// changed file is sent whole, and a 206 must continue exactly at the end of
// the partial file.
//
// A download whose connection drops or stalls resumes by itself from its
// .part file, up to Retries times with growing pauses, so a long download
// survives Wi-Fi hiccups; only a lasting problem fails it.
func (d *Downloader) Fetch(ctx context.Context, req Request, progress Progress) (string, error) {
	if progress == nil {
		progress = func(int64, int64) {}
	}
	tries := d.Retries
	if tries == 0 {
		tries = DefaultRetries
	}
	status := statusFrom(ctx)
	for attempt := 1; ; attempt++ {
		path, err := d.fetchOnce(ctx, &req, progress)
		var r retryable
		if err == nil || !errors.As(err, &r) || ctx.Err() != nil || attempt > tries {
			if err == nil && attempt > 1 {
				status("")
			}
			return path, err
		}
		wait := d.retryWait(attempt)
		if r.after > maxRetryAfter {
			return "", fmt.Errorf("%w; the server asks to wait %s, so try again later", err, r.after.Round(time.Minute))
		}
		wait = max(wait, r.after)
		what := fmt.Sprintf("connection lost (%s)", shortErr(err))
		if errors.Is(err, errStalled) {
			what = fmt.Sprintf("connection stalled (no data for %s)", d.stallTimeout())
		}
		status(fmt.Sprintf("%s; resuming in %s (%d/%d)", what, wait.Round(time.Second), attempt, tries))
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(wait):
		}
		status(fmt.Sprintf("resuming (%d/%d)…", attempt, tries))
	}
}

func (d *Downloader) retryWait(n int) time.Duration {
	if d.RetryWait != nil {
		return d.RetryWait(n)
	}
	return min(2*time.Second<<(n-1), 30*time.Second)
}

// shortErr is the last part of an error for the status line, like
// "connection reset by peer".
func shortErr(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 && i+2 < len(s) {
		s = s[i+2:]
	}
	return s
}

// fetchOnce is one attempt. Once it learns the file name from the server
// it stores it in req, so a retry resumes the same file.
func (d *Downloader) fetchOnce(ctx context.Context, req *Request, progress Progress) (string, error) {
	if progress == nil {
		progress = func(int64, int64) {}
	}
	if err := os.MkdirAll(req.Dir, 0o755); err != nil {
		return "", err
	}

	// With a known name, skip finished files and resume partial ones before
	// asking the server anything.
	name := req.FileName
	var dest string
	var have int64
	var meta partMeta
	if name != "" {
		if err := checkName(name, req.Kind); err != nil {
			return "", err
		}
		dest = filepath.Join(req.Dir, name)
		if st, err := os.Stat(dest); err == nil && !st.IsDir() {
			progress(st.Size(), st.Size())
			return dest, nil
		}
		have, meta = resumable(dest, req.URL)
	}

	// The attempt's own context, which the stall watchdog cancels.
	actx, cancel := context.WithCancel(ctx)
	defer cancel()
	// A connection that never answers is a stall too: limit the wait for
	// the response headers, but not the transfer after them.
	var noHeaders atomic.Bool
	headerTimer := time.AfterFunc(d.stallTimeout(), func() { noHeaders.Store(true); cancel() })
	resp, err := d.get(actx, req.URL, have, meta)
	headerTimer.Stop()
	if err != nil {
		if noHeaders.Load() && ctx.Err() == nil {
			return "", retryable{err: fmt.Errorf("%w: no answer for %s", errStalled, d.stallTimeout())}
		}
		if ctx.Err() == nil {
			return "", retryable{err: err} // could not connect, or the connection broke
		}
		return "", err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent:
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", fmt.Errorf("HTTP %d: this file needs a login; set HF_TOKEN (Hugging Face) or CIVITAI_TOKEN (Civitai) and try again", resp.StatusCode)
	case http.StatusRequestedRangeNotSatisfiable:
		// The .part file may already be complete. Finish it only when its
		// size is the server's total ("Content-Range: bytes */N").
		if dest != "" {
			total := rangeTotal(resp.Header.Get("Content-Range"))
			if total > 0 && total == have && sameVersion(meta, resp) {
				if err := finish(dest); err != nil {
					return "", fmt.Errorf("the download is complete but cannot be saved: %w", err)
				}
				progress(have, have)
				return dest, nil
			}
			discardPart(dest)
		}
		return "", fmt.Errorf("HTTP %d: the partial download did not match the file on the server and was deleted; start the download again", resp.StatusCode)
	default:
		err := fmt.Errorf("HTTP %d from %s", resp.StatusCode, resp.Request.URL.Host)
		if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusRequestTimeout {
			// A passing problem on the server's side; it may say how long
			// to wait.
			return "", retryable{err: err, after: retryAfter(resp.Header.Get("Retry-After"), time.Now())}
		}
		return "", err
	}
	if ct := resp.Header.Get("Content-Type"); strings.HasPrefix(ct, "text/html") {
		return "", ErrWebPage
	}
	// A name learned from the server on an earlier attempt: when this one
	// starts the file over, it must still be that file, or another file
	// (a ZIP, a newer model) would be saved under the old name.
	if req.inferred && resp.StatusCode == http.StatusOK {
		if got := nameFromResponse(resp); got != name {
			return "", fmt.Errorf("the link now gives another file (%s instead of %s); start the download again", got, name)
		}
	}

	if name == "" {
		name = nameFromResponse(resp)
		if err := checkName(name, req.Kind); err != nil {
			return "", err
		}
		dest = filepath.Join(req.Dir, name)
		if st, err := os.Stat(dest); err == nil && !st.IsDir() {
			progress(st.Size(), st.Size())
			return dest, nil
		}
		// The name is known only now. If a partial download of it exists,
		// ask again with a range, so pasted links resume too.
		if have, _ := resumable(dest, req.URL); have > 0 {
			resp.Body.Close()
			req.FileName, req.inferred = name, true
			return d.fetchOnce(ctx, req, progress)
		}
		req.FileName, req.inferred = name, true // a retry resumes this file
	}

	done := int64(0)
	flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	total := int64(-1) // size of the whole file, when known
	if resp.StatusCode == http.StatusPartialContent {
		// The piece must continue exactly at the end of the partial file,
		// run to the end of the file, and come from the same version.
		start, end, size := parseRange(resp.Header.Get("Content-Range"))
		lengthOK := resp.ContentLength < 0 || resp.ContentLength == end-start+1
		if have == 0 || start != have || size <= 0 || end != size-1 || !lengthOK || !sameVersion(meta, resp) {
			discardPart(dest)
			return "", fmt.Errorf("the server sent a piece that does not continue the partial download; it was deleted, start the download again")
		}
		flags, done, total = os.O_WRONLY|os.O_APPEND, have, size
	} else {
		// A fresh download replaces any partial file. Drop the old record
		// first, so a crash before the new one is written leaves no record
		// (the next attempt starts over) instead of old bytes labeled new.
		_ = os.Remove(dest + ".part.json")
		if resp.ContentLength >= 0 {
			total = resp.ContentLength
		}
	}

	f, err := os.OpenFile(dest+".part", flags, 0o644)
	if err != nil {
		return "", err
	}
	if flags&os.O_TRUNC != 0 {
		// The partial file is empty now; remember where it comes from, for
		// resuming. Without a record the next attempt simply starts over.
		writeMeta(dest, partMeta{URLHash: hashURL(req.URL), ETag: resp.Header.Get("ETag"), LastModified: resp.Header.Get("Last-Modified")})
	}
	var file io.Writer = f
	if d.wrapFile != nil {
		file = d.wrapFile(f)
	}
	w := &progressWriter{w: file, done: done, total: total, report: progress}
	progress(done, total)
	body := &stallReader{r: resp.Body}
	stalled := d.watchStall(actx, cancel, body)
	_, copyErr := io.Copy(w, body)
	closeErr := f.Close()
	progress(w.done, total)
	if w.writeErr != nil {
		// The disk, not the network: a retry would download data that
		// cannot be saved, so say why at once.
		return "", fmt.Errorf("cannot save the download: %w", w.writeErr)
	}
	if copyErr != nil {
		if stalled() {
			return "", retryable{err: fmt.Errorf("%w: no data for %s", errStalled, d.stallTimeout())}
		}
		if ctx.Err() == nil {
			return "", retryable{err: fmt.Errorf("download interrupted (run it again to resume): %w", copyErr)}
		}
		return "", fmt.Errorf("download interrupted (run it again to resume): %w", copyErr)
	}
	if closeErr != nil {
		return "", closeErr
	}
	if total >= 0 && w.done != total {
		return "", retryable{err: fmt.Errorf("download incomplete: got %d of %d bytes (run it again to resume)", w.done, total)}
	}
	if err := finish(dest); err != nil {
		return "", err
	}
	return dest, nil
}

// get sends the download request, with a guarded range when resuming.
func (d *Downloader) get(ctx context.Context, rawURL string, have int64, meta partMeta) (*http.Response, error) {
	client := d.Client
	if client == nil {
		client = http.DefaultClient
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("User-Agent", "dreambridge")
	if u, err := url.Parse(rawURL); err == nil {
		host := strings.TrimPrefix(strings.ToLower(u.Host), "www.")
		if host == "hf.co" {
			host = "huggingface.co"
		}
		// Go drops this header when a redirect leaves the host, so CDN
		// links signed by the site never see the token.
		if tok := d.Tokens[host]; tok != "" {
			httpReq.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	if have > 0 {
		httpReq.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
		// If the file changed, the server sends all of it (200) instead of a
		// piece that does not fit the partial file.
		if v := meta.validator(); v != "" {
			httpReq.Header.Set("If-Range", v)
		}
	}
	return client.Do(httpReq)
}

// partMeta is stored next to a partial download as "<name>.part.json".
// It keeps a hash of the link, not the link: pasted links can carry tokens.
type partMeta struct {
	URLHash      string `json:"url_sha256"`
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"last_modified,omitempty"`
}

// validator is the If-Range value. Weak ETags are not allowed there.
func (m partMeta) validator() string {
	if m.ETag != "" && !strings.HasPrefix(m.ETag, "W/") {
		return m.ETag
	}
	return m.LastModified
}

// resumable returns the size of dest's partial download when it can be
// resumed: it has a record, from the same link, with a validator. Otherwise
// it returns 0, and the download starts over.
func resumable(dest, rawURL string) (int64, partMeta) {
	st, err := os.Stat(dest + ".part")
	if err != nil || st.Size() == 0 {
		return 0, partMeta{}
	}
	var m partMeta
	data, err := os.ReadFile(dest + ".part.json")
	if err != nil || json.Unmarshal(data, &m) != nil || m.URLHash != hashURL(rawURL) || m.validator() == "" {
		return 0, partMeta{}
	}
	return st.Size(), m
}

// hashURL identifies a link without storing it.
func hashURL(rawURL string) string {
	sum := sha256.Sum256([]byte(rawURL))
	return hex.EncodeToString(sum[:])
}

func writeMeta(dest string, m partMeta) {
	data, _ := json.Marshal(m)
	_ = os.WriteFile(dest+".part.json", data, 0o600) // owner only
}

func discardPart(dest string) {
	_ = os.Remove(dest + ".part")
	_ = os.Remove(dest + ".part.json")
}

// finish turns the complete partial download into the final file.
func finish(dest string) error {
	if err := os.Rename(dest+".part", dest); err != nil {
		return err
	}
	_ = os.Remove(dest + ".part.json")
	return nil
}

// parseRange parses "bytes START-END/TOTAL". Missing parts are -1; an
// unknown total ("*") is -1 too.
func parseRange(cr string) (start, end, total int64) {
	start, end, total = -1, -1, -1
	var s, e int64
	if n, _ := fmt.Sscanf(cr, "bytes %d-%d/", &s, &e); n == 2 {
		start, end = s, e
	}
	total = rangeTotal(cr)
	return start, end, total
}

// sameVersion reports whether resp is from the version the partial download
// started with. A response without validators cannot be checked and counts
// as the same; If-Range already asked the server to send all of a changed file.
func sameVersion(meta partMeta, resp *http.Response) bool {
	if etag := resp.Header.Get("ETag"); etag != "" && meta.ETag != "" {
		return etag == meta.ETag
	}
	if lm := resp.Header.Get("Last-Modified"); lm != "" && meta.LastModified != "" {
		return lm == meta.LastModified
	}
	return true
}

// rangeTotal parses "bytes */TOTAL" or "bytes START-END/TOTAL" and returns
// TOTAL, or -1.
func rangeTotal(cr string) int64 {
	i := strings.LastIndexByte(cr, '/')
	if i < 0 {
		return -1
	}
	n, err := strconv.ParseInt(strings.TrimSpace(cr[i+1:]), 10, 64)
	if err != nil {
		return -1
	}
	return n
}

// nameFromResponse takes the file name from Content-Disposition, or from
// the last part of the final URL after redirects.
func nameFromResponse(resp *http.Response) string {
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		if _, params, err := mime.ParseMediaType(cd); err == nil {
			if n := params["filename"]; n != "" {
				return filepath.Base(n)
			}
		}
	}
	return path.Base(resp.Request.URL.Path)
}

// checkName rejects names that are not plain model file names.
func checkName(name string, kind Kind) error {
	if name == "" || name == "." || name == "/" || strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") {
		return fmt.Errorf("bad file name %q", name)
	}
	exts, notKind := ModelExts, ErrNotModel
	switch kind {
	case KindUpscaler:
		exts, notKind = UpscalerExts, ErrNotUpscaler
	case KindLoRA:
		exts, notKind = LoRAExts, ErrNotLoRA
	}
	if !exts[strings.ToLower(filepath.Ext(name))] {
		return fmt.Errorf("%w: %s", notKind, name)
	}
	return nil
}

// progressWriter counts bytes and reports at most every 100 ms.
type progressWriter struct {
	w           io.Writer
	done, total int64
	report      Progress
	last        time.Time
	writeErr    error // a failure writing the file, not reading the network
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	if err != nil {
		p.writeErr = err
	}
	p.done += int64(n)
	if now := time.Now(); now.Sub(p.last) >= 100*time.Millisecond {
		p.last = now
		p.report(p.done, p.total)
	}
	return n, err
}

func (d *Downloader) stallTimeout() time.Duration {
	if d.StallTimeout > 0 {
		return d.StallTimeout
	}
	return DefaultStallTimeout
}

// stallReader records when data last arrived.
type stallReader struct {
	r    io.Reader
	last atomic.Int64 // UnixNano of the last read that got data
}

func (s *stallReader) Read(p []byte) (int, error) {
	if s.last.Load() == 0 {
		s.last.Store(time.Now().UnixNano())
	}
	n, err := s.r.Read(p)
	if n > 0 {
		s.last.Store(time.Now().UnixNano())
	}
	return n, err
}

// watchStall cancels the attempt when the body sends no data for the stall
// timeout, which ends a read that would otherwise wait forever. It returns
// whether that happened.
func (d *Downloader) watchStall(ctx context.Context, cancel context.CancelFunc, body *stallReader) (stalled func() bool) {
	var hit atomic.Bool
	limit := d.stallTimeout()
	body.last.Store(time.Now().UnixNano())
	go func() {
		tick := time.NewTicker(min(limit/4, time.Second))
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if time.Since(time.Unix(0, body.last.Load())) > limit {
					hit.Store(true)
					cancel()
					return
				}
			}
		}
	}()
	return hit.Load
}

// retryAfter reads a Retry-After header: seconds, or an HTTP date. It is 0
// when missing or not understood.
func retryAfter(v string, now time.Time) time.Duration {
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

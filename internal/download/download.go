// Package download fetches model files over HTTP, with resume and progress.
// It also turns common page links (Hugging Face "blob" pages, Civitai model
// pages) into direct download links.
package download

import (
	"context"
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
	"time"
)

// ModelExts are the file types sd-server loads.
var ModelExts = map[string]bool{".gguf": true, ".safetensors": true, ".ckpt": true}

var (
	// ErrWebPage means the link returned a web page, for example a login page,
	// instead of a file.
	ErrWebPage = errors.New("the link returned a web page, not a file: copy the direct download link")
	// ErrNotModel means the file is not a model type sd-server loads.
	ErrNotModel = errors.New("not a model file (.gguf, .safetensors or .ckpt)")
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
}

// Progress reports downloaded and total bytes. total is -1 when unknown.
type Progress func(done, total int64)

// Downloader fetches files.
type Downloader struct {
	Client *http.Client
	// Tokens for sites that need a login, by host: "huggingface.co", "civitai.com".
	Tokens map[string]string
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
func (d *Downloader) Fetch(ctx context.Context, req Request, progress Progress) (string, error) {
	if progress == nil {
		progress = func(int64, int64) {}
	}
	client := d.Client
	if client == nil {
		client = http.DefaultClient
	}
	if err := os.MkdirAll(req.Dir, 0o755); err != nil {
		return "", err
	}

	// With a known name, skip finished files and resume partial ones before
	// asking the server anything.
	name := req.FileName
	var dest string
	var have int64
	if name != "" {
		if err := checkName(name); err != nil {
			return "", err
		}
		dest = filepath.Join(req.Dir, name)
		if st, err := os.Stat(dest); err == nil && !st.IsDir() {
			progress(st.Size(), st.Size())
			return dest, nil
		}
		if st, err := os.Stat(dest + ".part"); err == nil {
			have = st.Size()
		}
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, req.URL, nil)
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("User-Agent", "dreambridge")
	if u, err := url.Parse(req.URL); err == nil {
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
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent:
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", fmt.Errorf("HTTP %d: this file needs a login; set HF_TOKEN (Hugging Face) or CIVITAI_TOKEN (Civitai) and try again", resp.StatusCode)
	case http.StatusRequestedRangeNotSatisfiable:
		// The .part file is already complete or larger than the file.
		if dest != "" {
			if err := os.Rename(dest+".part", dest); err == nil {
				return dest, nil
			}
		}
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	default:
		return "", fmt.Errorf("HTTP %d from %s", resp.StatusCode, resp.Request.URL.Host)
	}
	if ct := resp.Header.Get("Content-Type"); strings.HasPrefix(ct, "text/html") {
		return "", ErrWebPage
	}

	if name == "" {
		name = nameFromResponse(resp)
		if err := checkName(name); err != nil {
			return "", err
		}
		dest = filepath.Join(req.Dir, name)
		if st, err := os.Stat(dest); err == nil && !st.IsDir() {
			progress(st.Size(), st.Size())
			return dest, nil
		}
	}

	flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	done := int64(0)
	if resp.StatusCode == http.StatusPartialContent && have > 0 {
		flags = os.O_WRONLY | os.O_APPEND
		done = have
	}
	total := int64(-1)
	if resp.ContentLength >= 0 {
		total = done + resp.ContentLength
	}

	f, err := os.OpenFile(dest+".part", flags, 0o644)
	if err != nil {
		return "", err
	}
	w := &progressWriter{w: f, done: done, total: total, report: progress}
	progress(done, total)
	_, copyErr := io.Copy(w, resp.Body)
	closeErr := f.Close()
	progress(w.done, total)
	if copyErr != nil {
		return "", fmt.Errorf("download interrupted (run it again to resume): %w", copyErr)
	}
	if closeErr != nil {
		return "", closeErr
	}
	if total >= 0 && w.done != total {
		return "", fmt.Errorf("download incomplete: got %d of %d bytes (run it again to resume)", w.done, total)
	}
	if err := os.Rename(dest+".part", dest); err != nil {
		return "", err
	}
	return dest, nil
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
func checkName(name string) error {
	if name == "" || name == "." || name == "/" || strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") {
		return fmt.Errorf("bad file name %q", name)
	}
	if !ModelExts[strings.ToLower(filepath.Ext(name))] {
		return fmt.Errorf("%w: %s", ErrNotModel, name)
	}
	return nil
}

// progressWriter counts bytes and reports at most every 100 ms.
type progressWriter struct {
	w           io.Writer
	done, total int64
	report      Progress
	last        time.Time
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.done += int64(n)
	if now := time.Now(); now.Sub(p.last) >= 100*time.Millisecond {
		p.last = now
		p.report(p.done, p.total)
	}
	return n, err
}

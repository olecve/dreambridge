package main

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/olecve/dreambridge/internal/tui"
)

// sd-server reports each LoRA it applies (stable-diffusion.cpp lora.hpp),
// per component when it names one ("unet: (…)"):
//
//	[I] (722 / 722) LoRA tensors have been applied, lora_file_path = /m/loras/x.safetensors --- lora.hpp:1135
//	[W] Only (0 / 722) LoRA tensors have been applied, lora_file_path = …
//	[W] (700 / 722) incompatible LoRA tensors have been skipped, lora_file_path = …
var (
	loraAppliedRe = regexp.MustCompile(`(?:(\S+): )?(?:Only )?\((\d+) / (\d+)\) LoRA tensors have been applied, lora_file_path = (.+?)(?: --- \S+)?$`)
	loraSkippedRe = regexp.MustCompile(`(?:(\S+): )?\((\d+) / (\d+)\) incompatible LoRA tensors have been skipped, lora_file_path = (.+?)(?: --- \S+)?$`)
)

// loraWatcher reads sd-server's output for those lines and keeps the latest
// result of each LoRA file, so the dashboard can say whether a LoRA really
// took effect. It is an io.Writer next to the log.
type loraWatcher struct {
	mu      sync.Mutex
	partial []byte
	// results by file name, then by component ("" when not named)
	results map[string]map[string]tui.LoRAResult
}

func (w *loraWatcher) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	data := append(w.partial, p...)
	for {
		i := strings.IndexByte(string(data), '\n')
		if i < 0 {
			break
		}
		w.line(strings.TrimRight(string(data[:i]), "\r"))
		data = data[i+1:]
	}
	if len(data) > 4096 {
		data = nil // a very long line without an end: not one of ours
	}
	w.partial = append(w.partial[:0], data...)
	return len(p), nil
}

func (w *loraWatcher) line(l string) {
	if m := loraAppliedRe.FindStringSubmatch(l); m != nil {
		// A new application: start fresh, since sd-server logs the
		// skipped line only when it skips something, right after this one.
		var r tui.LoRAResult
		r.Applied, _ = strconv.Atoi(m[2])
		r.Total, _ = strconv.Atoi(m[3])
		w.set(m[4], m[1], r)
	}
	if m := loraSkippedRe.FindStringSubmatch(l); m != nil {
		r := w.result(m[4], m[1])
		r.Skipped, _ = strconv.Atoi(m[2])
		r.Total, _ = strconv.Atoi(m[3])
		w.set(m[4], m[1], r)
	}
}

// loraKey is a logged LoRA path with forward slashes (Windows paths too).
func loraKey(path string) string {
	return strings.ReplaceAll(strings.TrimSpace(path), "\\", "/")
}

// relKey names a logged LoRA by its path inside dir, the LoRA folder, as the
// LoRA menu does ("portraits/style.safetensors"), so two files of the same
// name in different subfolders keep their own results. Outside dir it is
// the file name.
func relKey(path, dir string) string {
	d := strings.TrimSuffix(loraKey(dir), "/")
	if d != "" && strings.HasPrefix(strings.ToLower(path), strings.ToLower(d)+"/") {
		return path[len(d)+1:]
	}
	return filepath.Base(path)
}

func (w *loraWatcher) result(path, component string) tui.LoRAResult {
	return w.results[loraKey(path)][component]
}

func (w *loraWatcher) set(path, component string, r tui.LoRAResult) {
	if w.results == nil {
		w.results = map[string]map[string]tui.LoRAResult{}
	}
	key := loraKey(path)
	if w.results[key] == nil {
		w.results[key] = map[string]tui.LoRAResult{}
	}
	w.results[key][component] = r
}

// Results returns the latest result of each LoRA file, by its path inside
// dir, the LoRA folder (see relKey). Each
// component's line counts all of the file's tensors as its total, so the
// applied and skipped counts add up over components while the total is the
// file's, not their sum.
func (w *loraWatcher) Results(dir string) map[string]tui.LoRAResult {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := map[string]tui.LoRAResult{}
	for name, parts := range w.results {
		var sum tui.LoRAResult
		for _, r := range parts {
			sum.Applied += r.Applied
			sum.Skipped += r.Skipped
			sum.Total = max(sum.Total, r.Total)
		}
		sum.Applied = min(sum.Applied, sum.Total)
		sum.Skipped = min(sum.Skipped, sum.Total)
		out[relKey(name, dir)] = sum
	}
	return out
}

// reset forgets the results, when a new sd-server starts.
func (w *loraWatcher) reset() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.results, w.partial = nil, nil
}

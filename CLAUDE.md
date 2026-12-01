# CLAUDE.md

dreambridge serves an image generation HTTP API on macOS, Windows and Linux, so a web UI or app can use a desktop
GPU. For now the API is the Local Dream Android app's, so the same client works with both; it may drift later.
dreambridge forwards each request to an engine: `fake` (test patterns, no model) or `sdserver`
(stable-diffusion.cpp's `sd-server`).

User-facing docs are in `README.md`. Keep it up to date when behavior, flags or setup steps change.

## Commands

```sh
make test      # go vet + go test -race ./...  (run before every commit)
make build     # dist/dreambridge
make windows   # dist/windows-amd64/dreambridge.exe (cross-compiled, CGO_ENABLED=0)
make sdcpp-macos  # clone + build stable-diffusion.cpp with Metal into third_party/
./dist/dreambridge -engine fake   # run locally, no model needed
```

## Layout

| Path | What |
|---|---|
| `cmd/dreambridge` | Flags; `bridge` owns both ports and an `engine.Switch`, starts/stops `sd-server`, and implements `tui.Backend`; plain and `-test` modes |
| `internal/server` | The HTTP API (currently Local Dream compatible): `/generate` parsing and event stream, `/health`, `/tokenize`, `/upscale`, control port, `Events` hooks |
| `internal/tui` | Bubble Tea UI: model picker (download catalog in `catalog.go`) and dashboard; `State` collects server events and logs |
| `internal/diag` | Failure records (start, crash, generate, download) with sd-server's output tail; `Explain` maps known error texts to hints — add a rule there for each new failure you learn to recognize; `AnalyzeLogs` reads the last runs' logs (dashboard `a`, `-check-logs`), so keep its log message names in step with the code; `winevents.go` reads Windows crash records (`wevtutil`) and matches them to runs |
| `internal/modelinfo` | A model's or LoRA's family (SD 1.5, SDXL…) from its safetensors header (cross-attention width, trainer metadata), else its name |
| `internal/sysstat` | System and sd-server CPU/memory, one file per OS (no cgo: `/proc`, `kernel32`, `sysctl`/`vm_stat`/`ps`) |
| `internal/selftest` | One `/generate` through the bridge's own port, saved to `outputs/` (dashboard `t`, `-test`) |
| `internal/download` | Model downloads: Hugging Face / Civitai link normalizing, resume via `.part` files, progress, `HF_TOKEN` / `CIVITAI_TOKEN` |
| `internal/engine` | `Engine` interface, `Fake`, `SDServer`, and `Switch` (swap the engine while serving) |
| `internal/imageutil` | raw RGB / PNG / JPEG encoding, base64, resizing |
| `scripts/` | `build-sdcpp-macos.sh` (arm64, or x86_64 with `SDCPP_ARCH`), `package.sh` (release zips), `update.sh` / `update.ps1` / `update.bat` (packaged updaters, tested by `update_test.go` against a fake GitHub on localhost) |
| `.github/workflows/` | `ci.yml` (tests, cross-compiled binaries), `release.yml` (packages, pre-release on `v*` tags) |

## Rules

- **Dependencies:** Charm's Bubble Tea v2 and Lip Gloss v2 (and `x/ansi`) for the terminal UI only, the same stack as
  the sibling `devrun` project. Everything else uses the standard library. All dependencies must be pure Go, so
  `CGO_ENABLED=0` cross-compiling to Windows and Intel Macs keeps working.
- **Keep the API compatible with Local Dream's for now.** dreambridge reuses that API so one client works with both;
  mention Local Dream only in that sense, never as what dreambridge is. Field names, defaults, event names, error
  bodies and CORS headers come from Local Dream's source, not from guesses. A deliberate change away from it is
  allowed, but say so in the README's API section. The reference in
  [xororz/local-dream](https://github.com/xororz/local-dream):
  - `app/src/main/cpp/src/main.cpp`: routes, the event stream, `/upscale`, `/tokenize`, CORS headers
  - `app/src/main/cpp/src/RequestParser.hpp`: `/generate` fields and defaults
  - `app/src/main/java/io/github/xororz/localdream/remote/RemoteProtocol.kt`, `RemoteHostServer.kt`: control port
- **sd-server API:** the A1111-compatible routes in stable-diffusion.cpp `examples/server/routes_sdapi.cpp`.
  Check flags against `sd-server --help`.
- **Network:** listen on all interfaces by default (`-local-only` for 127.0.0.1).
  Clients reach the generation port at the control host's IP, always on 8081 unless configured.
- **TUI:** a Bubble Tea program (`internal/tui`) with two screens: the model picker and the dashboard. It talks to the
  bridge only through the `tui.Backend` interface, and reads requests, progress and logs from `tui.State`. Logs go to
  `State` and a log file; `-plain`, `-test`, or output that is not a terminal gives plain logs. Test the UI by calling
  `Update` with messages and checking `View().Content` (see `app_test.go`). To see the real screen, run it under
  `script` and replay the capture through `github.com/charmbracelet/x/vt`.
- **Diagnostics:** every failure must say why. Log with the request ID (`id=r42`), never log prompts or image data,
  record failures in `diag.Recorder` (with sd-server's output tail), and add an `Explain` rule when a new error text
  is understood. New user-visible state belongs in the diagnostics report (`bridge.Report` / `reportSections`).
- **Unsupported features return a clear 400**, never silently ignored (for example `ultrafix`, `reference_images`).
- **Engines:** `Generate` calls `progress` only from its own goroutine. The server serializes generation with a mutex.
  A new engine implements `engine.Engine` and is added to the `-engine` switch in `cmd/dreambridge/main.go`.
- **Tests:** every package has tests. HTTP behavior is tested through `httptest` with real requests.
  The `sdserver` engine is tested against a mock A1111 server, so no model is needed. Keep tests model-free.
- **Catalog entries** in `internal/tui/catalog.go` must be public, ungated files that `sd-server` loads. Check the URL
  and exact size with `curl -sIL` before adding one. Set `GPUNeed` from the file's tensor table (the GGUF or
  safetensors header, read with a range request) plus working memory, not from a guess based on the file name.
- **No model files in the repo.** `third_party/`, `dist/`, `models/`, `*.gguf`, `*.safetensors` are ignored.

## Commits

- Commit in small logical groups with clear messages: an imperative subject, and a body that explains why.
- **No AI attribution anywhere:** no `Co-Authored-By` trailers, no "Generated with Claude Code" lines in commits,
  PRs, docs or code.
- Repository: `github.com/olecve/dreambridge`, branch `main`. Releases come from `v*` tags through `release.yml`.

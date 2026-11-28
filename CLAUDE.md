# CLAUDE.md

dreambridge serves the Local Dream HTTP API on macOS, Windows and Linux. A web UI written for the
Local Dream Android app can use a desktop GPU without changes. dreambridge forwards each request to an
engine: `fake` (test patterns, no model) or `sdserver` (stable-diffusion.cpp's `sd-server`).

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
| `cmd/dreambridge` | Flags, finding/starting/stopping the `sd-server` child process, setup menu and dashboard wiring, running both ports |
| `internal/server` | Local Dream protocol: `/generate` parsing and event stream, `/health`, `/tokenize`, `/upscale`, control port, `Events` hooks |
| `internal/tui` | Setup menu (with the download catalog in `catalog.go`) and live dashboard, ANSI escape codes only; `render` is a pure function and is unit-tested |
| `internal/download` | Model downloads: Hugging Face / Civitai link normalizing, resume via `.part` files, progress, `HF_TOKEN` / `CIVITAI_TOKEN` |
| `internal/engine` | `Engine` interface, `Fake`, `SDServer` |
| `internal/imageutil` | raw RGB / PNG / JPEG encoding, base64, resizing |
| `scripts/` | `build-sdcpp-macos.sh` (arm64, or x86_64 with `SDCPP_ARCH`), `package.sh` (release zips) |
| `.github/workflows/` | `ci.yml` (tests, cross-compiled binaries), `release.yml` (packages, pre-release on `v*` tags) |

## Rules

- **Go standard library only.** No third-party modules. This keeps cross-compiling to Windows trivial.
- **Match Local Dream's API exactly.** Field names, defaults, event names, error bodies and CORS headers
  come from Local Dream's source, not from guesses. The sources of truth in
  [xororz/local-dream](https://github.com/xororz/local-dream):
  - `app/src/main/cpp/src/main.cpp`: routes, the event stream, `/upscale`, `/tokenize`, CORS headers
  - `app/src/main/cpp/src/RequestParser.hpp`: `/generate` fields and defaults
  - `app/src/main/java/io/github/xororz/localdream/remote/RemoteProtocol.kt`, `RemoteHostServer.kt`: control port
- **sd-server API:** the A1111-compatible routes in stable-diffusion.cpp `examples/server/routes_sdapi.cpp`.
  Check flags against `sd-server --help`.
- **Network:** listen on all interfaces by default, like Local Dream's host mode (`-local-only` for 127.0.0.1).
  Clients reach the generation port at the control host's IP, always on 8081 unless configured.
- **TUI:** no terminal library. The dashboard owns stdout; logs go to the `State` log panel and a log file.
  `-plain`, or output that is not a terminal, gives plain logs. Keep `render` free of I/O so it stays testable.
- **Unsupported features return a clear 400**, never silently ignored (for example `ultrafix`, `reference_images`).
- **Engines:** `Generate` calls `progress` only from its own goroutine. The server serializes generation with a mutex.
  A new engine implements `engine.Engine` and is added to the `-engine` switch in `cmd/dreambridge/main.go`.
- **Tests:** every package has tests. HTTP behavior is tested through `httptest` with real requests.
  The `sdserver` engine is tested against a mock A1111 server, so no model is needed. Keep tests model-free.
- **Catalog entries** in `internal/tui/catalog.go` must be public, ungated files that `sd-server` loads. Check the URL
  and exact size with `curl -sIL` before adding one.
- **No model files in the repo.** `third_party/`, `dist/`, `models/`, `*.gguf`, `*.safetensors` are ignored.

## Commits

- Commit in small logical groups with clear messages: an imperative subject, and a body that explains why.
- **No AI attribution anywhere:** no `Co-Authored-By` trailers, no "Generated with Claude Code" lines in commits,
  PRs, docs or code.
- Repository: `github.com/olecve/dreambridge`, branch `main`. Releases come from `v*` tags through `release.yml`.

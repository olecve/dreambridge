# dreambridge

Run Local Dream's image generation API on your Mac or Windows PC.

[Local Dream](https://github.com/xororz/local-dream) is an Android app that runs Stable Diffusion on the phone.
Its backend talks plain HTTP. `dreambridge` speaks the same HTTP API on a desktop machine, so a web UI made for
Local Dream can use a desktop GPU without changes.

`dreambridge` does not generate images itself. It forwards each request to an **engine**:

| Engine | What it is | Needs |
|---|---|---|
| `fake` | Draws a test pattern. For testing a client with no model. | nothing |
| `sdserver` | [stable-diffusion.cpp](https://github.com/leejet/stable-diffusion.cpp)'s `sd-server` | `sd-server` and a model file |

```
web UI ──HTTP──▶ dreambridge ──HTTP──▶ sd-server ──▶ GPU
                 :8081 :8808           (Metal on macOS, Vulkan on Windows)
```

**Contents:** [Quick test](#quick-test-no-model) · [macOS setup](#macos-setup) · [Windows setup](#windows-setup) ·
[Connect your web UI](#connect-your-web-ui) · [Models](#models) · [API](#api) · [Flags](#flags) ·
[Development](#development) · [Troubleshooting](#troubleshooting) · [Status](#status)

---

## Quick test (no model)

Needs Go 1.25 or newer.

```sh
git clone https://github.com/olecve/dreambridge && cd dreambridge
make build
./dist/dreambridge -engine fake
```

In another terminal:

```sh
curl -N -X POST localhost:8081/generate -d '{"prompt":"a knight","steps":4,"output_format":"png"}'
```

You get four `progress` events, then a `complete` event with a base64 PNG.

---

## macOS setup

These steps are for Apple Silicon Macs. For an Intel Mac, see [docs/intel-mac.md](docs/intel-mac.md).
To build everything from source with Homebrew, see [docs/build-macos.md](docs/build-macos.md).

### 1. Install tools

```sh
brew install go cmake ninja   # ninja is optional, it makes builds faster
```

Xcode is not needed. The Command Line Tools are enough (`xcode-select --install`).

### 2. Get `sd-server`

**Option A: build it (recommended).** About 2 minutes on an M3:

```sh
make sdcpp-macos
```

This clones stable-diffusion.cpp into `third_party/` and builds it with Metal.
The binary is `third_party/stable-diffusion.cpp/build/bin/sd-server`.
Use `SDCPP_REF=<tag or commit> make sdcpp-macos` to pin a version.

**Option B: download a prebuilt build.** The [releases page](https://github.com/leejet/stable-diffusion.cpp/releases)
has a `...-bin-Darwin-macOS-...-arm64.zip` with `sd-server` and `libstable-diffusion.dylib`. Keep both files in the
same folder. macOS may block a downloaded binary; allow it in System Settings → Privacy & Security, or run
`xattr -d com.apple.quarantine sd-server libstable-diffusion.dylib`.

### 3. Get a model

See [Models](#models). The smallest working test model is 683 MB:

```sh
mkdir -p models
curl -L -o models/sdxs-512-q8.gguf \
  https://huggingface.co/concedo/sdxs-512-tinySDdistilled-GGUF/resolve/main/sdxs-512-tinySDdistilled_Q8_0.gguf
```

### 4. Run

```sh
make build
./dist/dreambridge -engine sdserver \
  -sd-server-bin ./third_party/stable-diffusion.cpp/build/bin/sd-server \
  -default-steps 1 -default-cfg 1 \
  -- -m models/sdxs-512-q8.gguf
```

- Arguments after `--` go to `sd-server`. `dreambridge` adds `--listen-ip` and `--listen-port` itself.
- The ports open right away. `GET /health` returns 503 until the model is loaded, then 200.
- `Ctrl+C` stops both `dreambridge` and `sd-server`.

Check it:

```sh
curl -s localhost:8081/health -w '%{http_code}\n'
curl -N -X POST localhost:8081/generate -d '{"prompt":"a red fox in snow","steps":1,"cfg":1,"output_format":"png"}'
```

---

## Windows setup

For a Windows PC with an AMD, Intel or NVIDIA GPU, for example an ASUS Zephyrus G14 with a Radeon RX 6800S.
To build from source with Scoop, see [docs/build-windows.md](docs/build-windows.md).
`sd-server` uses Vulkan, which works on all three GPU brands with a normal driver.

### 1. Get `dreambridge.exe`

Build it on any machine with Go. Cross-compiling needs no extra tools:

```sh
make windows   # creates dist/windows-amd64/dreambridge.exe
```

Copy `dreambridge.exe` to the PC, for example to `C:\dreambridge\`.

### 2. Get `sd-server.exe`

1. Open the [stable-diffusion.cpp releases page](https://github.com/leejet/stable-diffusion.cpp/releases).
2. Download `sd-master-<commit>-bin-win-vulkan-x64.zip` (about 31 MB).
3. Unzip **all** files into `C:\dreambridge\sdcpp\`. `sd-server.exe` needs the `.dll` files next to it.

```powershell
Expand-Archive .\sd-master-*-bin-win-vulkan-x64.zip -DestinationPath C:\dreambridge\sdcpp
```

There is also a `win-rocm` build for AMD GPUs. Vulkan is the safer choice for older Radeon cards (RDNA2, such as the RX 6000 series),
which ROCm on Windows may not support.

### 3. Get a model

Download a model into `C:\dreambridge\models\` (see [Models](#models)), or copy the files from your Mac:

```powershell
mkdir C:\dreambridge\models
curl.exe -L -o C:\dreambridge\models\sdxs-512-q8.gguf https://huggingface.co/concedo/sdxs-512-tinySDdistilled-GGUF/resolve/main/sdxs-512-tinySDdistilled_Q8_0.gguf
```

### 4. Run

In PowerShell:

```powershell
cd C:\dreambridge
.\dreambridge.exe -engine sdserver `
  -sd-server-bin C:\dreambridge\sdcpp\sd-server.exe `
  -default-steps 1 -default-cfg 1 `
  -- -m C:\dreambridge\models\sdxs-512-q8.gguf
```

Check it in a second PowerShell window:

```powershell
curl.exe -s http://localhost:8081/health
curl.exe -N -X POST http://localhost:8081/generate -d '{\"prompt\":\"a red fox in snow\",\"steps\":1,\"cfg\":1}'
```

If the web UI runs on another device, add `-listen-all` and allow `dreambridge.exe` when Windows Firewall asks.

---

## Connect your web UI

Point the web UI at the machine running `dreambridge`, the same way you point it at the phone:

| Port | Use | Flag |
|---|---|---|
| **8081** | Generation: `/generate`, `/health`, `/tokenize`, `/upscale` | `-port` |
| **8808** | Host-mode control: `/info`, `/models`, `/select`, `/status`, `/stop` | `-control-port` (`0` turns it off) |

- **Same machine:** `http://localhost:8081`.
- **Another device on the LAN:** start with `-listen-all`, then use `http://<computer IP>:8081`.
  On macOS, find the IP with `ipconfig getifaddr en0`; on Windows, with `ipconfig`.
- **Host mode:** a client that calls `/select` sees `running` in `/status` as soon as `sd-server` has a model.
  The catalog in `/models` lists one model. Set what it shows with `-model-id`, `-model-name`, `-model-size`, `-sdxl`
  and the `-default-*` flags.

There is no authentication, the same as Local Dream. Use `-listen-all` only on a network you trust.

---

## Models

`sd-server` loads standard model files: `.safetensors`, `.ckpt` and `.gguf`. Some good starting points:

| Model | Size | Settings | Notes |
|---|---|---|---|
| [SDXS-512 Q8_0](https://huggingface.co/concedo/sdxs-512-tinySDdistilled-GGUF) | 683 MB | `steps 1`, `cfg 1` | Smallest. Very fast, low quality. Good for checking the setup |
| [SD 1.5 fp16](https://huggingface.co/Comfy-Org/stable-diffusion-v1-5-archive) (`v1-5-pruned-emaonly-fp16.safetensors`) | 2.1 GB | 20 steps, cfg 7, 512×512 | The same family the phone runs, so timings are comparable |
| SDXL fine-tunes | ~6.5 GB | 20–30 steps, cfg 5–7, 1024×1024 | Better quality. Tight on 8 GB GPUs |
| FLUX.2 Klein, Qwen Image, Z-Image | varies | see the stable-diffusion.cpp docs | Need extra files (text encoder, VAE) passed as more `sd-server` arguments |

For models that need several files, pass them after `--` the way the
[stable-diffusion.cpp model docs](https://github.com/leejet/stable-diffusion.cpp/tree/master/docs/models) describe,
for example `-- --diffusion-model ... --vae ... --llm ...`.

**Important for 1-step models:** the web UI sends its own `steps` and `cfg`. For SDXS, set the UI to 1 step and CFG 1,
or the image comes out wrong. The `-default-steps` and `-default-cfg` flags only change what `/models` suggests.

---

## API

The API follows Local Dream's backend (`app/src/main/cpp/src/main.cpp` and `RequestParser.hpp` in the Local Dream repo).

### `POST /generate`

JSON body:

| Field | Default | Notes |
|---|---|---|
| `prompt` | required | |
| `negative_prompt` | `""` | |
| `steps` | 20 | 1–150 |
| `cfg` | 7.5 | |
| `seed` | random | Unsigned 32-bit. Negative means random |
| `width`, `height` | 512 | 64–4096, multiples of 8. `size` sets both |
| `scheduler` | `dpm` | `dpm`, `euler_a`, `euler`, `lcm`, `dpm_sde`, each optionally with `_karras` |
| `image` | – | img2img source: base64 PNG/JPEG, `data:` prefix allowed. Resized to `width`×`height` |
| `mask` | – | Inpainting mask, same format. White marks the area to repaint. Needs `image` |
| `denoise_strength` | 0.6 | 0–1, for img2img |
| `show_diffusion_process` | false | Ask for preview images in `progress` events |
| `show_diffusion_stride` | 1 | One preview every N steps |
| `preview_format`, `output_format` | `raw` | `raw`, `png` or `jpeg` |

Response: a `text/event-stream`:

```
event: progress
data: {"type":"progress","step":1,"total_steps":20}

event: complete
data: {"type":"complete","image":"<base64>","format":"png","seed":42,"width":512,"height":512,
       "channels":3,"generation_time_ms":5123,"first_step_time_ms":310}
```

- On failure during generation, the stream ends with `event: error` and `{"type":"error","message":"..."}`.
- An invalid request gets HTTP 400 with `{"error":{"message":"...","type":"request_error"}}` before any stream starts.
- `raw` means base64 of packed RGB bytes, `width × height × 3`.
- Closing the connection cancels the generation, and `dreambridge` interrupts `sd-server`.
- `ultrafix` and `reference_images` are not supported yet and return 400. Other unknown fields are ignored.

### Other routes

| Route | Notes |
|---|---|
| `GET /health` | 200 when ready. 503 with a reason, for example when `sd-server` has no model |
| `POST /tokenize` | `{"prompt":"..."}` → `{"count":N,"max_length":0,"overflow_offset":-1}`. The count is an estimate; the real CLIP tokenizer splits rare words into more tokens |
| `POST /upscale` | Raw RGB body plus `X-Image-Width`, `X-Image-Height`, `X-Upscaler-Path` headers → 4× JPEG. The `fake` engine only; `sdserver` returns 501 |
| `GET /info`, `GET /models`, `POST /select`, `GET /status`, `POST /stop` | Host-mode control port, as in Local Dream's `RemoteProtocol.kt` |

All routes answer CORS preflights, so a browser page on another origin can call them.

### Scheduler mapping

| Local Dream | sd-server sampler |
|---|---|
| `dpm` | `dpm++2m` |
| `euler_a` | `euler_a` |
| `euler` | `euler` |
| `lcm` | `lcm` |
| `dpm_sde` | `dpm++2m_sde` |
| `*_karras` | same sampler, `karras` schedule |

---

## Flags

Run `dreambridge -h` for the full list.

| Flag | Default | Meaning |
|---|---|---|
| `-engine` | `fake` | `fake` or `sdserver` |
| `-port` | 8081 | Generation port |
| `-control-port` | 8808 | Control port; `0` turns it off |
| `-host` | `127.0.0.1` | Listen address |
| `-listen-all` | off | Listen on all interfaces (LAN access) |
| `-sd-url` | `http://127.0.0.1:1234` | Where `sd-server` listens |
| `-sd-server-bin` | – | Start this `sd-server`. Arguments after `--` go to it |
| `-fake-step-delay` | 100ms | Time per step for the `fake` engine |
| `-model-id`, `-model-name`, `-model-size`, `-sdxl` | engine name, 512 | What `/models` shows |
| `-default-steps`, `-default-cfg`, `-default-scheduler` | 20, 7, `dpm` | Defaults shown in `/models` |
| `-version` | | Print the version |

---

## Development

Build guides: [macOS (Homebrew)](docs/build-macos.md) · [Intel Mac](docs/intel-mac.md) · [Windows (Scoop)](docs/build-windows.md).

```sh
make test      # go vet + tests with the race detector
make build     # dist/dreambridge for this machine
make windows   # dist/windows-amd64/dreambridge.exe
make macos     # dist/darwin-arm64/dreambridge
make linux     # dist/linux-amd64/dreambridge
```

The code uses only the Go standard library.

| Path | What |
|---|---|
| `cmd/dreambridge` | Flags, starting `sd-server`, running both ports |
| `internal/server` | The Local Dream HTTP protocol: request parsing, event stream, control port |
| `internal/engine` | The `Engine` interface, the `fake` engine and the `sdserver` engine |
| `internal/imageutil` | Raw RGB, PNG and JPEG encoding, resizing |
| `scripts/build-sdcpp-macos.sh` | Builds stable-diffusion.cpp with Metal |

To add an engine (for example ComfyUI), implement `engine.Engine` and add it to the `-engine` switch in `cmd/dreambridge/main.go`.

---

## Troubleshooting

| Problem | Fix |
|---|---|
| `/health` returns 503 "no models loaded" | Pass a model after `--`: `-- -m path/to/model`. Check the `sd-server` lines in the log for load errors |
| `/health` returns 503 "not reachable" | `sd-server` is not running, or `-sd-url` points to the wrong port |
| `sd-server exited` right after start | Run `sd-server` alone with the same arguments to see its error. On Windows, check that all `.dll` files are next to `sd-server.exe` |
| Garbage image with SDXS | Use 1 step and CFG 1 |
| Web UI on another device cannot connect | Start with `-listen-all`; allow the app in the firewall; use the computer's LAN IP |
| Out of memory with SDXL | Use a quantized `.gguf` model, or add `sd-server` options from its docs (for example `--vae-tiling`) after `--` |
| macOS: "cannot be opened because the developer cannot be verified" | Only for downloaded builds. Run `xattr -d com.apple.quarantine <file>` |

---

## Status

Tested:

- Unit and HTTP tests for every package, with the race detector.
- The `fake` engine end to end with `curl`, including the control port.
- The `sdserver` engine with the macOS Metal build of `sd-server` and no model: the health and error paths work.
- The Windows `.exe` cross-compiles.

Not tested yet:

- Generating a real image through `sd-server`.
- Running on Windows.
- `sd-server` preview images in `progress` events (only tested against a mock).

Not implemented: `ultrafix`, `reference_images` (FLUX.2 Klein / Qwen Image editing), `/upscale` with `sdserver`.

## License

No license chosen yet. Local Dream itself is CC BY-NC 4.0; `dreambridge` contains no Local Dream code,
only a compatible implementation of its HTTP API.

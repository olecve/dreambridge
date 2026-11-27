# ld-adapter

`ld-adapter` serves the [Local Dream](https://github.com/xororz/local-dream) HTTP API on a desktop machine.
A web UI made for Local Dream can talk to a Mac or a Windows PC as if it were the phone.

The adapter does not generate images itself. It forwards each request to an engine:

| Engine | What it is | Needs |
|---|---|---|
| `fake` | Draws a test pattern. Use it to test a client without a model. | nothing |
| `sdserver` | [stable-diffusion.cpp](https://github.com/leejet/stable-diffusion.cpp)'s `sd-server` | an `sd-server` binary and a model |

```
web UI ──HTTP──▶ ld-adapter ──HTTP──▶ sd-server (Metal on macOS, Vulkan on Windows)
```

## Quick start

Test with the fake engine (no model needed):

```sh
make build
./dist/ld-adapter -engine fake
curl -N -X POST localhost:8081/generate -d '{"prompt":"a knight","steps":4,"output_format":"png"}'
```

Use stable-diffusion.cpp:

```sh
./dist/ld-adapter -engine sdserver \
  -sd-server-bin ./third_party/stable-diffusion.cpp/build/bin/sd-server \
  -- -m /path/to/model.safetensors
```

Arguments after `--` go to `sd-server`. The adapter sets `--listen-ip` and `--listen-port` from `-sd-url`.
You can also start `sd-server` yourself and pass only `-sd-url`.

Run `ld-adapter -h` for all flags.

## API

The adapter listens on the same ports as Local Dream.

**Generation port, 8081** (`-port`):

| Route | Notes |
|---|---|
| `POST /generate` | JSON body, server-sent events back: `progress` events, then `complete` or `error` |
| `GET /health` | 200 when ready, 503 with a reason when not (for example, no model loaded) |
| `POST /tokenize` | Approximate token count. The real CLIP tokenizer splits rare words into more tokens |
| `POST /upscale` | Raw RGB in, JPEG out (4x). Fake engine only; `sdserver` answers 501 |

**Control port, 8808** (`-control-port`, `0` turns it off): `/info`, `/models`, `/select`, `/status`, `/stop`,
as in Local Dream's host mode. The catalog lists one model, set by `-model-id`, `-model-name` and the `-default-*` flags.

By default the adapter listens on `127.0.0.1` only. Use `-listen-all` for LAN access. There is no authentication,
the same as Local Dream.

### `/generate` fields

Supported: `prompt`, `negative_prompt`, `steps`, `cfg`, `seed`, `width`, `height`, `size`, `scheduler`,
`image`, `mask`, `denoise_strength`, `show_diffusion_process`, `show_diffusion_stride`, `preview_format`, `output_format`.
Defaults are the same as Local Dream's: 20 steps, CFG 7.5, `dpm`, 512x512, `raw` output.

- **Formats:** `raw` is base64 of packed RGB bytes (3 channels); `png` and `jpeg` are base64 files.
- **Images:** `image` and `mask` are base64 PNG or JPEG, with or without a `data:` prefix. They are resized to `width` x `height`.
  White in the mask marks the area to repaint.
- **Schedulers:** Local Dream names map to `sd-server` samplers: `dpm` → DPM++ 2M, `euler_a` → Euler A, `euler`, `lcm`,
  `dpm_sde` → DPM++ 2M SDE. A `_karras` suffix selects the Karras schedule.
- **Not supported:** `ultrafix` and `reference_images` return 400. Other unknown fields are ignored.
- **Previews:** only when the engine has them. `sd-server` progress may come without images.

## Building

```sh
make test       # vet + tests with the race detector
make build      # ./dist/ld-adapter for this machine
make windows    # ./dist/windows-amd64/ld-adapter.exe, cross-compiled
make sdcpp-macos  # stable-diffusion.cpp with Metal, into third_party/
```

The adapter uses only the Go standard library, so cross-compiling needs no extra tools.

### stable-diffusion.cpp

- **macOS:** `make sdcpp-macos`. Needs `cmake` (`brew install cmake`); `ninja` is optional. Xcode is not needed.
- **Windows (AMD/Intel/NVIDIA GPU):** download a prebuilt Vulkan build from the
  [releases page](https://github.com/leejet/stable-diffusion.cpp/releases) (an asset with `win` and `vulkan` in its name),
  and point `-sd-server-bin` at its `sd-server.exe`.

On startup, the Metal build compiles its GPU shaders from source. `/health` answers 503 until `sd-server` has a model.

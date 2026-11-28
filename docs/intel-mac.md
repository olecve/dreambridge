# Intel Mac

There is a ready-made Intel package on the [release page](https://github.com/olecve/dreambridge/releases):
`dreambridge-<version>-macos-x64-intel.zip`. The Apple Silicon package does not run on an Intel Mac.

## What to expect

- **dreambridge** runs normally.
- **sd-server** comes in two builds, because GPU support on Intel Macs is uncertain:
  - `sdcpp/sd-server` uses Metal. ggml's Metal backend is built for Apple Silicon GPUs; on Intel or AMD GPUs it
    may fail, run slowly or produce broken images.
  - `sdcpp/sd-server-cpu` uses only the CPU. It works on every supported Intel Mac, but it is slow:
    very roughly 1–3 minutes per SD 1.5 image (512×512, 20 steps) on an Intel i7/i9. Start with the small SDXS model (1 step).
- **GPU memory:** the Metal build starts on an Intel Iris Plus GPU, but that GPU gets only about 1.5 GB.
  SD 1.5 models need about 1.6 GB for the UNet alone, so generation fails with `cannot make enough memory
  available on MTL0`. Quantized SD 1.5 files (Q4_0, Q8_0) do not help much: their convolution weights stay fp16, so the
  UNet is still about 1.3 GB. The small SDXS model (UNet about 0.5 GB) fits. CPU only (press `s` on the dashboard)
  works with any model, but it is very slow.
- **Requirements:** macOS 12 (Monterey) or newer, and a CPU with AVX2 (Intel Macs from 2013 on).
- The Intel builds are cross-compiled on Apple Silicon and tested there under Rosetta only, not on a real Intel Mac yet.

## Use the package

```sh
cd ~/Downloads && unzip dreambridge-*-macos-x64-intel.zip
cd dreambridge-*-macos-x64-intel
xattr -dr com.apple.quarantine .   # the binaries are not signed
./dreambridge                      # model picker, uses the Metal sd-server
```

Put model files in the `models` folder first, or choose "Enter a path to a model file…" in the picker.

If the Metal build fails or gives broken images, use the CPU-only build:

```sh
./start-cpu.sh ~/models/sdxs.gguf
```

## Is the GPU used?

Look at the `ggml_metal_device_init` lines at the start of the log (the dashboard's log panel, or the full log file):

- `GPU name: ...` followed by normal generation means Metal is in use.
- Errors in those lines mean Metal does not work on this Mac; use `start-cpu.sh`.

Compare the `generation_time_ms` value in the `complete` event between the two builds, and keep the faster one.

## Build from source

### 1. Install tools

```sh
xcode-select --install          # Command Line Tools; skip if already installed
brew install go cmake ninja
```

Go 1.26 needs macOS 12 (Monterey) or newer.

### 2. Build dreambridge

```sh
git clone https://github.com/olecve/dreambridge
cd dreambridge
make test build                 # dist/dreambridge, built for Intel (amd64) automatically
```

### 3. Build sd-server

```sh
SDCPP_ARCH=x86_64 ./scripts/build-sdcpp-macos.sh
```

This makes both builds, in about 5–10 minutes each on an older Intel CPU:

- `third_party/stable-diffusion.cpp/build-x86_64-metal/bin/sd-server` (Metal)
- `third_party/stable-diffusion.cpp/build-x86_64-cpu/bin/sd-server` (CPU only)

The same command also works on an Apple Silicon Mac, which cross-compiles the Intel builds.

### 4. Run

```sh
./dist/dreambridge -model ~/models/sdxs.gguf \
  -sd-server-bin ./third_party/stable-diffusion.cpp/build-x86_64-metal/bin/sd-server
```

Use `build-x86_64-cpu` in place of `build-x86_64-metal` for the CPU-only build. For SDXS, set the web UI to 1 step and CFG 1.

To build the release zips, including the Intel one, run `make package` after building both architectures
(see [build-macos.md](build-macos.md)).

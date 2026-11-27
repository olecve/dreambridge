# Intel Mac

The prebuilt macOS package is for Apple Silicon (arm64) only. An Intel Mac cannot run it,
because Rosetta translates Intel apps for Apple Silicon, not the other way around.
On an Intel Mac, build everything from source.

## What to expect

- **dreambridge** builds and runs normally.
- **sd-server** builds, but GPU support is uncertain. ggml's Metal backend is built for Apple Silicon GPUs.
  On Intel Macs it may turn itself off, run slowly, or produce broken images. Then `sd-server` runs on the CPU.
- **CPU speed** is low: very roughly 1–3 minutes per SD 1.5 image (512×512, 20 steps) on an Intel i7/i9.
  Start with the small SDXS model (1 step).
- Intel Macs with an AMD Radeon GPU (some MacBook Pro 16" and iMac models) may do better with Metal. This is not tested.

## 1. Install tools

```sh
xcode-select --install          # Command Line Tools; skip if already installed
brew install go cmake ninja gh
gh auth login                   # the repository is private
```

Go 1.25 needs macOS 12 (Monterey) or newer.

## 2. Build dreambridge

```sh
gh repo clone olecve/dreambridge
cd dreambridge
make test build                 # dist/dreambridge, built for Intel (amd64) automatically
```

Do not use `make package` here. It builds the Apple Silicon and Windows zips.

## 3. Build sd-server

Try the Metal build first:

```sh
make sdcpp-macos
```

The binary is `third_party/stable-diffusion.cpp/build/bin/sd-server`. On an older Intel CPU the build takes
about 5–10 minutes.

If Metal does not work (errors at startup, or garbage images), build a CPU-only `sd-server` from the same checkout:

```sh
cmake -S third_party/stable-diffusion.cpp -B third_party/stable-diffusion.cpp/build-cpu \
  -G Ninja -DCMAKE_BUILD_TYPE=Release
cmake --build third_party/stable-diffusion.cpp/build-cpu
```

The binary is then `third_party/stable-diffusion.cpp/build-cpu/bin/sd-server`.

## 4. Run

Test without a model first:

```sh
./dist/dreambridge -engine fake
```

Then with a model (the [Models](../README.md#models) section of the README has download links):

```sh
./dist/dreambridge -engine sdserver \
  -sd-server-bin ./third_party/stable-diffusion.cpp/build/bin/sd-server \
  -- -m ~/models/sdxs.gguf
```

Use `build-cpu/bin/sd-server` in place of `build/bin/sd-server` if you built the CPU version.
For SDXS, set the web UI to 1 step and CFG 1.

## Is the GPU used?

Look at the `ggml_metal_device_init` lines at the start of the log:

- `GPU name: ...` followed by normal generation means Metal is in use.
- Errors in those lines, or no Metal lines at all, mean `sd-server` runs on the CPU.

Compare the `generation_time_ms` value in the `complete` event between the Metal and the CPU build,
and keep the faster one.

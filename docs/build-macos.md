# Build on macOS (Apple Silicon)

The [release page](https://github.com/olecve/dreambridge/releases) has a ready-to-run macOS zip.
Build from source when you want the latest code, or a different stable-diffusion.cpp version.
For an Intel Mac, see [intel-mac.md](intel-mac.md).

## 1. Install tools

With [Homebrew](https://brew.sh):

```sh
xcode-select --install          # Command Line Tools; skip if already installed
brew install go cmake ninja gh
gh auth login                   # the repository is private
```

Xcode itself is not needed. ggml embeds the Metal shader source and compiles it when `sd-server` starts.
`ninja` is optional; it makes the build faster.

## 2. Build dreambridge

```sh
gh repo clone olecve/dreambridge
cd dreambridge
make test build                 # dist/dreambridge
```

## 3. Build sd-server

```sh
make sdcpp-macos
```

This clones stable-diffusion.cpp into `third_party/` and builds it with Metal. It takes about 2 minutes on an M3.
The binary is `third_party/stable-diffusion.cpp/build/bin/sd-server`.

To build a specific stable-diffusion.cpp version:

```sh
SDCPP_REF=<tag or commit> make sdcpp-macos
```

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

For SDXS, set the web UI to 1 step and CFG 1.

## 5. Optional: build the release zips

```sh
SDCPP_ARCH=x86_64 ./scripts/build-sdcpp-macos.sh   # optional: the Intel builds, for the Intel zip
VERSION=v0.2.1 make package     # dist/packages/*.zip
```

This makes the macOS arm64 and Windows x64 zips, plus the macOS Intel zip when the Intel builds exist.
It downloads the official Windows Vulkan `sd-server` (about 30 MB) and uses your local builds for macOS.
The [release workflow](../README.md#cicd) does the same on GitHub when a `v*` tag is pushed.

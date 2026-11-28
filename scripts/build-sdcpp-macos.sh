#!/usr/bin/env bash
# Builds stable-diffusion.cpp's sd-server and sd-cli for macOS.
#
#   ./scripts/build-sdcpp-macos.sh                 # Apple Silicon, Metal
#   SDCPP_ARCH=x86_64 ./scripts/build-sdcpp-macos.sh   # Intel: Metal and CPU-only builds
#   SDCPP_REF=<tag or commit> ./scripts/...        # a specific revision (default: master)
#   SDCPP_DIR=<path> ./scripts/...                 # checkout location
#
# Needs: git, cmake, Apple clang (Command Line Tools). Xcode is not needed:
# ggml embeds the Metal shader source and compiles it at startup.
#
# Output, under $SDCPP_DIR (default third_party/stable-diffusion.cpp):
#   arm64:  build/bin/{sd-server,sd-cli}
#   x86_64: build-x86_64-metal/bin/{sd-server,sd-cli} and build-x86_64-cpu/bin/{sd-server,sd-cli}
#
# The Intel builds can be made on Apple Silicon (cross-compiled). They target
# macOS 12+ and CPUs with AVX2 (Intel Macs from 2013 on), not the build machine.
set -euo pipefail

cd "$(dirname "$0")/.."
SRC="${SDCPP_DIR:-third_party/stable-diffusion.cpp}"
REF="${SDCPP_REF:-master}"
ARCH="${SDCPP_ARCH:-arm64}"

if [ ! -d "$SRC/.git" ]; then
  git clone --depth 1 --branch master https://github.com/leejet/stable-diffusion.cpp "$SRC"
fi
if [ "$REF" != "master" ]; then
  git -C "$SRC" fetch --depth 1 origin "$REF"
  git -C "$SRC" checkout -q FETCH_HEAD
fi
# Only the submodules these builds use; this skips NVIDIA CUTLASS (~140 MB).
git -C "$SRC" submodule update --init --depth 1 ggml thirdparty/libwebp thirdparty/libwebm examples/server/frontend

GENERATOR=()
command -v ninja >/dev/null && GENERATOR=(-G Ninja)

build() { # build <dir> <cmake args...>
  local dir="$1"
  shift
  cmake -S "$SRC" -B "$SRC/$dir" "${GENERATOR[@]}" -DCMAKE_BUILD_TYPE=Release "$@"
  cmake --build "$SRC/$dir" --config Release
  echo
  echo "Built $SRC/$dir/bin:"
  ls -la "$SRC/$dir/bin"
}

case "$ARCH" in
  arm64)
    build build -DSD_METAL=ON
    ;;
  x86_64)
    intel=(-DCMAKE_OSX_ARCHITECTURES=x86_64 -DCMAKE_OSX_DEPLOYMENT_TARGET=12.0 -DGGML_NATIVE=OFF)
    build build-x86_64-metal "${intel[@]}" -DSD_METAL=ON
    build build-x86_64-cpu "${intel[@]}" -DSD_METAL=OFF -DGGML_METAL=OFF
    ;;
  *)
    echo "SDCPP_ARCH must be arm64 or x86_64, got $ARCH" >&2
    exit 1
    ;;
esac

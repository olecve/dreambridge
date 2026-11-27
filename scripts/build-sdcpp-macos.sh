#!/usr/bin/env bash
# Builds stable-diffusion.cpp's sd-server and sd-cli with the Metal backend.
#
#   ./scripts/build-sdcpp-macos.sh            # latest master
#   SDCPP_REF=<commit or tag> ./scripts/...   # a specific revision
#
# Needs: git, cmake, Apple clang (Command Line Tools). Xcode is not needed:
# ggml embeds the Metal shader source and compiles it at startup.
# Output: third_party/stable-diffusion.cpp/build/bin/{sd-server,sd-cli}
set -euo pipefail

cd "$(dirname "$0")/.."
SRC=third_party/stable-diffusion.cpp
REF="${SDCPP_REF:-master}"

if [ ! -d "$SRC/.git" ]; then
  git clone --depth 1 --branch master https://github.com/leejet/stable-diffusion.cpp "$SRC"
fi
if [ "$REF" != "master" ]; then
  git -C "$SRC" fetch --depth 1 origin "$REF"
  git -C "$SRC" checkout FETCH_HEAD
fi
# Only the submodules the Metal build uses; this skips NVIDIA CUTLASS (~140 MB).
git -C "$SRC" submodule update --init --depth 1 ggml thirdparty/libwebp thirdparty/libwebm examples/server/frontend

GENERATOR=()
command -v ninja >/dev/null && GENERATOR=(-G Ninja)
cmake -S "$SRC" -B "$SRC/build" "${GENERATOR[@]}" -DCMAKE_BUILD_TYPE=Release -DSD_METAL=ON
cmake --build "$SRC/build" --config Release

echo
echo "Built:"
ls -la "$SRC/build/bin"

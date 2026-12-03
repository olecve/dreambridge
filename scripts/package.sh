#!/usr/bin/env bash
# Builds ready-to-run zips for Windows (x64, Vulkan), macOS on Apple Silicon (Metal)
# and, when its builds exist, macOS on Intel (Metal, plus a CPU-only fallback).
# Each zip holds dreambridge, a matching stable-diffusion.cpp sd-server, start scripts and licenses.
#
#   VERSION=v0.1.0 ./scripts/package.sh
#
# Inputs:
#   SDCPP_RELEASE   stable-diffusion.cpp release tag for the Windows Vulkan build
#                   (default: master-1141-e637c7b)
#   SDCPP_DIR       stable-diffusion.cpp checkout (default: third_party/stable-diffusion.cpp)
#                   with build/bin (Apple Silicon) and optionally build-x86_64-metal/bin and
#                   build-x86_64-cpu/bin (Intel). See build-sdcpp-macos.sh.
#
# Output: dist/packages/dreambridge-<version>-{windows-x64-vulkan,macos-arm64-metal,macos-x64-intel}.zip
set -euo pipefail

cd "$(dirname "$0")/.."
VERSION="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
SDCPP_RELEASE="${SDCPP_RELEASE:-master-1141-e637c7b}"
SDCPP_DIR="${SDCPP_DIR:-third_party/stable-diffusion.cpp}"
SDCPP_COMMIT="${SDCPP_RELEASE##*-}"

OUT=dist/packages
CACHE=dist/cache
rm -rf "$OUT"
mkdir -p "$OUT" "$CACHE"
LDFLAGS="-s -w -X main.version=$VERSION"

# --- Windows -----------------------------------------------------------------
WIN="$OUT/dreambridge-$VERSION-windows-x64-vulkan"
mkdir -p "$WIN/sdcpp"
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags "$LDFLAGS" -o "$WIN/dreambridge.exe" ./cmd/dreambridge

WIN_ZIP="sd-master-$SDCPP_COMMIT-bin-win-vulkan-x64.zip"
if [ ! -f "$CACHE/$WIN_ZIP" ]; then
  curl -fL -o "$CACHE/$WIN_ZIP.part" \
    "https://github.com/leejet/stable-diffusion.cpp/releases/download/$SDCPP_RELEASE/$WIN_ZIP"
  mv "$CACHE/$WIN_ZIP.part" "$CACHE/$WIN_ZIP"
fi
unzip -q "$CACHE/$WIN_ZIP" -d "$WIN/sdcpp"
# The upstream start scripts are for sd-server alone; ours replace them.
rm -f "$WIN/sdcpp/start-server.bat" "$WIN/sdcpp/start-server.sh"

cat > "$WIN/start.bat" <<'EOF'
@echo off
rem Usage: start.bat [C:\path\to\model.gguf] [more sd-server arguments]
rem With no model, dreambridge shows its model picker. Double-clicking dreambridge.exe does the same.
if "%~1"=="" (
  "%~dp0dreambridge.exe"
  exit /b
)
set MODEL=%~1
shift
set REST=
:collect
if "%~1"=="" goto run
set REST=%REST% %1
shift
goto collect
:run
"%~dp0dreambridge.exe" -model "%MODEL%" --%REST%
EOF
cat > "$WIN/start-fake.bat" <<'EOF'
@echo off
rem Starts dreambridge with the fake engine: no model, test images only.
"%~dp0dreambridge.exe" -engine fake %*
EOF
cp scripts/update.ps1 scripts/update.bat "$WIN/"
# Windows line ends for cmd, whatever the files above were written with.
perl -pi -e 's/\r?\n/\r\n/' "$WIN"/*.bat
mkdir -p "$WIN/models" "$WIN/logs"

# --- macOS -------------------------------------------------------------------
check_commit() { # check_commit <build dir>
  local built
  built="$(git -C "$SDCPP_DIR" rev-parse --short=7 HEAD)"
  if [ "$built" != "$SDCPP_COMMIT" ]; then
    echo "warning: macOS sd-server in $1 is from $built, Windows from $SDCPP_COMMIT" >&2
  fi
}

# mac_package <dir> <goarch> <sd-server build dir> [CPU-only build dir]
mac_package() {
  local dir="$1" goarch="$2" bin="$SDCPP_DIR/$3/bin" cpu="${4:-}"
  mkdir -p "$dir/sdcpp" "$dir/models" "$dir/logs"
  CGO_ENABLED=0 GOOS=darwin GOARCH="$goarch" go build -ldflags "$LDFLAGS" -o "$dir/dreambridge" ./cmd/dreambridge
  cp "$bin/sd-server" "$bin/sd-cli" "$dir/sdcpp/"
  if [ -n "$cpu" ]; then
    cp "$SDCPP_DIR/$cpu/bin/sd-server" "$dir/sdcpp/sd-server-cpu"
  fi
  cp "$SDCPP_DIR/LICENSE" "$dir/sdcpp/stable-diffusion.cpp.txt"
  cp "$SDCPP_DIR/ggml/LICENSE" "$dir/sdcpp/ggml.txt"

  cat > "$dir/start.sh" <<'EOF'
#!/bin/sh
# Usage: ./start.sh [/path/to/model.gguf] [more sd-server arguments]
# With no model, dreambridge shows its model picker (the same as running ./dreambridge).
DIR="$(cd "$(dirname "$0")" && pwd)"
if [ -z "$1" ]; then
  exec "$DIR/dreambridge"
fi
MODEL="$1"
shift
exec "$DIR/dreambridge" -model "$MODEL" -- "$@"
EOF
  cat > "$dir/start-fake.sh" <<'EOF'
#!/bin/sh
# Starts dreambridge with the fake engine: no model, test images only.
DIR="$(cd "$(dirname "$0")" && pwd)"
exec "$DIR/dreambridge" -engine fake "$@"
EOF
  if [ -n "$cpu" ]; then
    cat > "$dir/start-cpu.sh" <<'EOF'
#!/bin/sh
# Like start.sh, but with the CPU-only sd-server. Use it when the Metal build
# fails or gives broken images on this Intel Mac.
# Usage: ./start-cpu.sh /path/to/model.gguf [more sd-server arguments]
DIR="$(cd "$(dirname "$0")" && pwd)"
if [ -z "$1" ]; then
  echo "Usage: ./start-cpu.sh /path/to/model.gguf [more sd-server arguments]"
  exit 1
fi
MODEL="$1"
shift
exec "$DIR/dreambridge" -model "$MODEL" -sd-server-bin "$DIR/sdcpp/sd-server-cpu" -- "$@"
EOF
  fi
  cp scripts/update.sh "$dir/update.sh"
  chmod +x "$dir"/*.sh "$dir/dreambridge" "$dir/sdcpp/"*
}

if [ ! -x "$SDCPP_DIR/build/bin/sd-server" ]; then
  echo "missing $SDCPP_DIR/build/bin/sd-server: run 'make sdcpp-macos' or set SDCPP_DIR" >&2
  exit 1
fi
check_commit build
MAC="$OUT/dreambridge-$VERSION-macos-arm64-metal"
mac_package "$MAC" arm64 build
PACKAGES=("$WIN" "$MAC")

if [ -x "$SDCPP_DIR/build-x86_64-metal/bin/sd-server" ] && [ -x "$SDCPP_DIR/build-x86_64-cpu/bin/sd-server" ]; then
  MAC_INTEL="$OUT/dreambridge-$VERSION-macos-x64-intel"
  mac_package "$MAC_INTEL" amd64 build-x86_64-metal build-x86_64-cpu
  PACKAGES+=("$MAC_INTEL")
else
  echo "note: no Intel sd-server builds, skipping the Intel package (SDCPP_ARCH=x86_64 ./scripts/build-sdcpp-macos.sh)" >&2
fi

# --- Shared files ------------------------------------------------------------
for dir in "${PACKAGES[@]}"; do
  cp README.md "$dir/README.md"
  sed -e "s/@VERSION@/$VERSION/" -e "s/@SDCPP@/$SDCPP_RELEASE/" > "$dir/README.txt" <<'EOF'
dreambridge @VERSION@
Serves an image generation HTTP API on this computer (for now compatible with the
Local Dream app's API, so either kind of client works).
Engine: stable-diffusion.cpp sd-server, release @SDCPP@ (in the sdcpp folder).

QUICK START
  1. Start dreambridge:
       Windows: double-click dreambridge.exe
       macOS:   run ./dreambridge in Terminal
  2. A list shows the models in the "models" folder. Pick one with the arrow keys
     and press Enter. No models yet? Choose one under "Download" (the small SDXS
     test model needs steps 1 and CFG 1 in your UI), or "Paste a link" for a
     Hugging Face or Civitai link. "Fake engine" = test images, no model needed.
  3. The dashboard shows the addresses to use, for example:
       192.168.1.20   control :8808   generation :8081
     Point your client there (a web UI, or the Local Dream app: enter just the IP).

  Press t in the dashboard to generate a test image into the "outputs" folder.
  To update to the newest release, stop dreambridge and run update.bat (Windows)
  or ./update.sh (macOS). Your models, logs, outputs and settings stay.
  Logs of the last 10 runs are in the "logs" folder; d writes a diagnostics report.
  /health returns 503 until the model is loaded, then 200.
  q (or Ctrl+C) stops dreambridge and sd-server.

OTHER DEVICES (phone, another PC)
  dreambridge listens on the whole network.
  Allow it in the firewall when asked (Windows: private networks).
  Use -local-only to allow this computer only.

MORE OPTIONS
  dreambridge -model models/model.gguf     skip the menu
  dreambridge -engine fake                 test images, no model
  dreambridge -h                           all flags
  Arguments after -- go to sd-server, for example: -model m.gguf -- --vae-tiling

macOS: these binaries are not signed. If macOS blocks them, run in this folder:
    xattr -dr com.apple.quarantine .

Full guide: README.md in this folder.
EOF
done

if [ -n "${MAC_INTEL:-}" ]; then
  cat >> "$MAC_INTEL/README.txt" <<'EOF'

INTEL MACS
  sdcpp/sd-server uses Metal. Metal support on Intel GPUs is uncertain: if sd-server
  fails to start, or the images are broken, use the CPU-only build instead:
    ./start-cpu.sh ~/models/model.gguf
  The CPU build is slow: roughly 1-3 minutes per SD 1.5 image. Start with SDXS.
  Needs macOS 12 or newer and an Intel Mac from 2013 or later.
EOF
fi

# --- Zip -----------------------------------------------------------------------
(
  cd "$OUT"
  for dir in */; do
    dir="${dir%/}"
    zip -qry "$dir.zip" "$dir"
  done
  shasum -a 256 ./*.zip | sed 's#  \./#  #' > SHA256SUMS
)
echo
ls -lh "$OUT"/*.zip
cat "$OUT/SHA256SUMS"

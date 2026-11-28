#!/usr/bin/env bash
# Builds ready-to-run zips for Windows (x64, Vulkan) and macOS (Apple Silicon, Metal).
# Each zip holds dreambridge, a matching stable-diffusion.cpp sd-server, start scripts and licenses.
#
#   VERSION=v0.1.0 ./scripts/package.sh
#
# Inputs:
#   SDCPP_RELEASE   stable-diffusion.cpp release tag for the Windows Vulkan build
#                   (default: master-1141-e637c7b)
#   SDCPP_DIR       stable-diffusion.cpp checkout with a Metal build in build/bin
#                   (default: third_party/stable-diffusion.cpp, see build-sdcpp-macos.sh)
#
# Output: dist/packages/dreambridge-<version>-{windows-x64-vulkan,macos-arm64-metal}.zip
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
rem With no model, dreambridge shows its setup menu. Double-clicking dreambridge.exe does the same.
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
mkdir -p "$WIN/models"

# --- macOS -------------------------------------------------------------------
MAC="$OUT/dreambridge-$VERSION-macos-arm64-metal"
mkdir -p "$MAC/sdcpp"
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags "$LDFLAGS" -o "$MAC/dreambridge" ./cmd/dreambridge

MAC_SDSERVER="$SDCPP_DIR/build/bin/sd-server"
if [ ! -x "$MAC_SDSERVER" ]; then
  echo "missing $MAC_SDSERVER: run 'make sdcpp-macos' or set SDCPP_DIR" >&2
  exit 1
fi
built_commit="$(git -C "$SDCPP_DIR" rev-parse --short=7 HEAD)"
if [ "$built_commit" != "$SDCPP_COMMIT" ]; then
  echo "warning: macOS sd-server is from $built_commit, Windows from $SDCPP_COMMIT" >&2
fi
cp "$MAC_SDSERVER" "$SDCPP_DIR/build/bin/sd-cli" "$MAC/sdcpp/"
cp "$SDCPP_DIR/LICENSE" "$MAC/sdcpp/stable-diffusion.cpp.txt"
cp "$SDCPP_DIR/ggml/LICENSE" "$MAC/sdcpp/ggml.txt"

cat > "$MAC/start.sh" <<'EOF'
#!/bin/sh
# Usage: ./start.sh [/path/to/model.gguf] [more sd-server arguments]
# With no model, dreambridge shows its setup menu (the same as running ./dreambridge).
DIR="$(cd "$(dirname "$0")" && pwd)"
if [ -z "$1" ]; then
  exec "$DIR/dreambridge"
fi
MODEL="$1"
shift
exec "$DIR/dreambridge" -model "$MODEL" -- "$@"
EOF
cat > "$MAC/start-fake.sh" <<'EOF'
#!/bin/sh
# Starts dreambridge with the fake engine: no model, test images only.
DIR="$(cd "$(dirname "$0")" && pwd)"
exec "$DIR/dreambridge" -engine fake "$@"
EOF
chmod +x "$MAC/start.sh" "$MAC/start-fake.sh" "$MAC/dreambridge" "$MAC/sdcpp/"*
mkdir -p "$MAC/models"

# --- Shared files ------------------------------------------------------------
for dir in "$WIN" "$MAC"; do
  cp README.md "$dir/README.md"
  sed -e "s/@VERSION@/$VERSION/" -e "s/@SDCPP@/$SDCPP_RELEASE/" > "$dir/README.txt" <<'EOF'
dreambridge @VERSION@
Serves the Local Dream HTTP API on this computer.
Engine: stable-diffusion.cpp sd-server, release @SDCPP@ (in the sdcpp folder).

QUICK START
  1. Put model files (.gguf, .safetensors) in the "models" folder.
     Small test model (683 MB, set steps 1 and CFG 1 in your UI):
       https://huggingface.co/concedo/sdxs-512-tinySDdistilled-GGUF
  2. Start dreambridge:
       Windows: double-click dreambridge.exe
       macOS:   run ./dreambridge in Terminal
     A menu lists the models. Type a number and press Enter ("f" = test images, no model).
  3. The dashboard shows the addresses to use, for example:
       192.168.1.20   control :8808   generation :8081
     Point your web UI there, or enter the IP in the Local Dream app.

  /health returns 503 until the model is loaded, then 200.
  Ctrl+C stops dreambridge and sd-server.

OTHER DEVICES (phone, another PC)
  dreambridge listens on the whole network, like Local Dream's host mode.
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

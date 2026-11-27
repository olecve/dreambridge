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
rem Usage: start.bat C:\path\to\model.gguf [more sd-server arguments]
rem For dreambridge flags (for example -listen-all), run dreambridge.exe directly; see README.txt.
if "%~1"=="" (
  echo Usage: start.bat C:\path\to\model.gguf [more sd-server arguments]
  echo Test without a model: start-fake.bat
  exit /b 1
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
"%~dp0dreambridge.exe" -engine sdserver -sd-server-bin "%~dp0sdcpp\sd-server.exe" -- -m "%MODEL%"%REST%
EOF
cat > "$WIN/start-fake.bat" <<'EOF'
@echo off
rem Starts dreambridge with the fake engine: no model, test images only.
"%~dp0dreambridge.exe" -engine fake %*
EOF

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
# Usage: ./start.sh /path/to/model.gguf [more sd-server arguments]
# For dreambridge flags (for example -listen-all), run ./dreambridge directly; see README.txt.
set -e
DIR="$(cd "$(dirname "$0")" && pwd)"
if [ -z "$1" ]; then
  echo "Usage: ./start.sh /path/to/model.gguf [more sd-server arguments]"
  echo "Test without a model: ./start-fake.sh"
  exit 1
fi
MODEL="$1"
shift
exec "$DIR/dreambridge" -engine sdserver -sd-server-bin "$DIR/sdcpp/sd-server" -- -m "$MODEL" "$@"
EOF
cat > "$MAC/start-fake.sh" <<'EOF'
#!/bin/sh
# Starts dreambridge with the fake engine: no model, test images only.
DIR="$(cd "$(dirname "$0")" && pwd)"
exec "$DIR/dreambridge" -engine fake "$@"
EOF
chmod +x "$MAC/start.sh" "$MAC/start-fake.sh" "$MAC/dreambridge" "$MAC/sdcpp/"*

# --- Shared files ------------------------------------------------------------
for dir in "$WIN" "$MAC"; do
  cp README.md "$dir/README.md"
  sed -e "s/@VERSION@/$VERSION/" -e "s/@SDCPP@/$SDCPP_RELEASE/" > "$dir/README.txt" <<'EOF'
dreambridge @VERSION@
Serves the Local Dream HTTP API on this computer.
Engine: stable-diffusion.cpp sd-server, release @SDCPP@ (in the sdcpp folder).

QUICK START
  Test without a model:   start-fake  (start-fake.bat on Windows, ./start-fake.sh on macOS)
  Run with a model:       start <model file>
                          Windows: start.bat C:\models\model.gguf
                          macOS:   ./start.sh ~/models/model.gguf

  Then point your web UI at http://localhost:8081 (generation)
  and http://localhost:8808 (host-mode control).

  /health returns 503 until the model is loaded, then 200.
  Ctrl+C stops dreambridge and sd-server.

MORE OPTIONS
  Run dreambridge directly, for example to allow LAN access:
    dreambridge -engine sdserver -sd-server-bin sdcpp/sd-server -listen-all -- -m model.gguf
  Arguments after -- go to sd-server. "dreambridge -h" lists all flags.

  Small test model (683 MB, use steps 1 and cfg 1 in your UI):
    https://huggingface.co/concedo/sdxs-512-tinySDdistilled-GGUF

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

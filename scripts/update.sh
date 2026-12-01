#!/bin/sh
# Updates this dreambridge folder to the newest release.
#
#   ./update.sh        check, ask, then download and install
#   ./update.sh -y     do not ask
#
# It replaces the program files only (dreambridge, sdcpp/, the scripts and
# the READMEs); models/, logs/, outputs/ and settings.json stay. The files it
# replaces are kept in .update/previous/ until the next update.
# Stop dreambridge first: a running program is not replaced.
set -eu

REPO_API="${DREAMBRIDGE_UPDATE_API:-https://api.github.com/repos/olecve/dreambridge/releases?per_page=10}"
DIR="$(cd "$(dirname "$0")" && pwd)"
WORK="$DIR/.update"
YES=0
[ "${1:-}" = "-y" ] && YES=1

fail() { echo "update: $*" >&2; exit 1; }

[ -x "$DIR/dreambridge" ] || fail "no dreambridge in $DIR: run this script from the dreambridge folder"

# Which package this computer needs.
if [ -n "${DREAMBRIDGE_UPDATE_PLATFORM:-}" ]; then
  PLATFORM="$DREAMBRIDGE_UPDATE_PLATFORM"
elif [ "$(uname -s)" = Darwin ]; then
  # hw.optional.arm64 is 1 on Apple Silicon, also in a Terminal run under Rosetta.
  if [ "$(sysctl -n hw.optional.arm64 2>/dev/null || echo 0)" = 1 ]; then
    PLATFORM=macos-arm64-metal
  else
    PLATFORM=macos-x64-intel
  fi
else
  fail "no release package for $(uname -s); build from source instead"
fi

# A running dreambridge or sd-server from this folder would be replaced under
# itself. lsof finds a program by its file, however it was started (./dreambridge
# or a full path); pgrep, which matches command lines, is the fallback.
running() {
  if command -v lsof >/dev/null 2>&1; then
    for f in "$DIR/dreambridge" "$DIR"/sdcpp/*; do
      if [ -f "$f" ] && lsof -t "$f" >/dev/null 2>&1; then
        return 0
      fi
    done
    return 1
  fi
  pgrep -f "$DIR/dreambridge" >/dev/null 2>&1 || pgrep -f "$DIR/sdcpp/" >/dev/null 2>&1
}
if running; then
  fail "dreambridge is running from this folder: stop it (q in the dashboard), then run the update again"
fi

CURRENT="$("$DIR/dreambridge" -version 2>/dev/null | awk '{print $2}')"
echo "Installed: ${CURRENT:-unknown}"

echo "Checking for a newer release..."
RELEASES="$(curl -fsSL -H 'Accept: application/vnd.github+json' "$REPO_API")" ||
  fail "could not reach GitHub; check the connection and try again"
# The newest release comes first, pre-releases included.
LATEST="$(printf '%s' "$RELEASES" | grep -o '"tag_name": *"[^"]*"' | head -n 1 | sed 's/.*"\([^"]*\)"$/\1/')"
[ -n "$LATEST" ] || fail "no releases found"
echo "Newest:    $LATEST"
if [ "$LATEST" = "$CURRENT" ]; then
  echo "Already up to date."
  exit 0
fi

NAME="dreambridge-$LATEST-$PLATFORM"
url_of() { # url_of <file name>: its download link in this release
  printf '%s' "$RELEASES" | grep -o '"browser_download_url": *"[^"]*"' | sed 's/.*"\([^"]*\)"$/\1/' |
    grep "/$LATEST/$1\$" | head -n 1
}
ZIP_URL="$(url_of "$NAME.zip")"
SUMS_URL="$(url_of SHA256SUMS)"
[ -n "$ZIP_URL" ] || fail "release $LATEST has no $NAME.zip"
[ -n "$SUMS_URL" ] || fail "release $LATEST has no SHA256SUMS to check the download against"

if [ "$YES" != 1 ]; then
  printf 'Download and install %s (about 40-60 MB)? [y/N] ' "$LATEST"
  read -r answer || answer=""
  case "$answer" in y | Y | yes) ;; *) echo "Not updated."; exit 0 ;; esac
fi

mkdir -p "$WORK"
# One update at a time: two would share .update/. mkdir is atomic; the lock
# holds this script's PID, so the lock of an update that was killed is taken
# over instead of blocking every later one.
LOCK="$WORK/lock"
if ! mkdir "$LOCK" 2>/dev/null; then
  owner="$(cat "$LOCK/pid" 2>/dev/null || true)"
  if [ -n "$owner" ] && kill -0 "$owner" 2>/dev/null; then
    fail "another update of this folder is running (process $owner); wait for it to finish"
  fi
  rm -rf "$LOCK"
  mkdir "$LOCK" || fail "another update of this folder just started; wait for it to finish"
fi
echo $$ >"$LOCK/pid"
trap 'rm -rf "$LOCK"' EXIT
trap 'exit 1' INT TERM
echo "Downloading $NAME.zip..."
# -C - resumes a download that stopped before.
curl -fL --retry 5 -C - -o "$WORK/$NAME.zip.part" "$ZIP_URL" || fail "the download failed; run the update again to resume it"
curl -fsSL -o "$WORK/SHA256SUMS" "$SUMS_URL" || fail "could not download SHA256SUMS"
WANT="$(grep " $NAME.zip\$" "$WORK/SHA256SUMS" | awk '{print $1}')"
if command -v shasum >/dev/null 2>&1; then
  GOT="$(shasum -a 256 "$WORK/$NAME.zip.part" | awk '{print $1}')"
else
  GOT="$(sha256sum "$WORK/$NAME.zip.part" | awk '{print $1}')"
fi
if [ -z "$WANT" ] || [ "$WANT" != "$GOT" ]; then
  rm -f "$WORK/$NAME.zip.part"
  fail "the download does not match SHA256SUMS; nothing was changed"
fi
mv "$WORK/$NAME.zip.part" "$WORK/$NAME.zip"

rm -rf "$WORK/new"
unzip -q "$WORK/$NAME.zip" -d "$WORK/new" || fail "could not unpack $NAME.zip; nothing was changed"
NEW="$WORK/new/$NAME"
[ -x "$NEW/dreambridge" ] || fail "$NAME.zip has no dreambridge; nothing was changed"

# Move the old program files aside, then the new ones in. mv keeps a running
# copy of this script readable: the shell holds the old file. If a move fails,
# put back what was moved, so the folder is never half old and half new, and
# keep the last good backup (.update/previous) until the new one is complete.
BACKUP="$WORK/previous.new"
rm -rf "$BACKUP"
mkdir -p "$BACKUP"
SWAPPED="" # name|whether it existed before, one per line
FAILED=""
for f in "$NEW"/*; do
  base="$(basename "$f")"
  case "$base" in models | logs | outputs | settings.json) continue ;; esac
  existed=0
  if [ -e "$DIR/$base" ]; then existed=1; fi
  SWAPPED="$SWAPPED$base|$existed
"
  if [ "$existed" = 1 ] && ! mv "$DIR/$base" "$BACKUP/$base"; then FAILED="$base"; break; fi
  if ! mv "$f" "$DIR/$base"; then FAILED="$base"; break; fi
done
if [ -n "$FAILED" ]; then
  restored=1
  while IFS='|' read -r base existed; do
    [ -n "$base" ] || continue
    if [ -e "$BACKUP/$base" ]; then # moved aside: the old one goes back
      { rm -rf "${DIR:?}/$base" && mv "$BACKUP/$base" "$DIR/$base"; } || restored=0
    elif [ "$existed" = 0 ]; then # new in this release: take it out again
      rm -rf "${DIR:?}/$base" || restored=0
    fi
  done <<SWAPS
$SWAPPED
SWAPS
  if [ "$restored" = 1 ]; then
    fail "could not replace $FAILED; the previous version was put back, nothing changed"
  fi
  fail "could not replace $FAILED, nor put everything back: the old files are in .update/previous.new"
fi
rm -rf "$WORK/previous"
mv "$BACKUP" "$WORK/previous"
rm -rf "$WORK/new" "$WORK/$NAME.zip" "$WORK/SHA256SUMS"
# Downloads made by curl are not quarantined, but a copy of the folder might be.
xattr -dr com.apple.quarantine "$DIR/dreambridge" "$DIR/sdcpp" 2>/dev/null || true

echo "Updated to $LATEST. The previous version is in .update/previous/."
echo "Start it again with ./dreambridge"

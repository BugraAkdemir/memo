#!/usr/bin/env bash
# Put the macOS engines into binaries/darwin, from pinned official releases.
#
#   scripts/fetch_macos_engines.sh [target]      default target: binaries/darwin
#
#   metal/   llama.cpp for Apple silicon (arm64, with its Metal backend)
#   cpu/     llama.cpp for Intel Macs (x86_64), and sqlite-vec for both
#
# These files used to be committed to git. The committed copy could not start on
# any Mac: llama-server links to libllama-server-impl, libllama-common, libmtmd
# and libllama, and none of the four was there; it was also built for macOS 26
# only. Fetching the complete official build and checking it fixes both, and
# keeps binaries out of the repository. The checksums are what makes this safe:
# the script stops when a download is not byte for byte the pinned file.
#
# To move to a newer llama.cpp: change LLAMA_TAG and the two checksums (GitHub
# shows them as the asset's digest), then let the macOS build workflow run
# scripts/check_macos_engines.sh, which starts the engine with a small model.
set -euo pipefail

LLAMA_TAG=b12359
LLAMA_ARM64_SHA=82b00abc740160e1b9980e6cc79c117345fa34af058c80e6c0a69aa8ddccde75
LLAMA_X64_SHA=25320d529077ef5a3d16e7b5da26438f221d88c8c0930a32b0c79457f5eede56
VEC_TAG=v0.1.9
VEC_ARM64_SHA=8282126333399ddfe98bbbcc7a1936e7252625aac49df056a98be602e46bfd29
VEC_X64_SHA=53ad76e400786515e2edcaed2f01271dda846316390b761fadbd2dcf56aa4713

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="${1:-$ROOT/binaries/darwin}"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d' ' -f1
}

# fetch <url> <sha256> <file>
fetch() {
  echo "  $1"
  curl -fsSL --retry 5 --retry-delay 5 --connect-timeout 30 -o "$3" "$1"
  local got
  got="$(sha256 "$3")"
  if [ "$got" != "$2" ]; then
    echo "checksum mismatch for $1" >&2
    echo "  expected $2" >&2
    echo "  got      $got" >&2
    exit 1
  fi
}

LLAMA_URL="https://github.com/ggml-org/llama.cpp/releases/download/$LLAMA_TAG/llama-$LLAMA_TAG-bin-macos"
VEC_URL="https://github.com/asg017/sqlite-vec/releases/download/$VEC_TAG/sqlite-vec-${VEC_TAG#v}-loadable-macos"

echo "Fetching llama.cpp $LLAMA_TAG and sqlite-vec $VEC_TAG for macOS"
fetch "$LLAMA_URL-arm64.tar.gz" "$LLAMA_ARM64_SHA" "$TMP/arm64.tgz"
fetch "$LLAMA_URL-x64.tar.gz" "$LLAMA_X64_SHA" "$TMP/x64.tgz"
fetch "$VEC_URL-aarch64.tar.gz" "$VEC_ARM64_SHA" "$TMP/vec-arm64.tgz"
fetch "$VEC_URL-x86_64.tar.gz" "$VEC_X64_SHA" "$TMP/vec-x64.tgz"

# The server and the libraries it is linked to, by the names it asks for
# ("libllama.1.dylib"). In the release these are links next to a versioned file;
# zip and R2 do not keep links, so real files are copied. The other programs of
# the release (cli, bench, quantize, ...) are not used by Memo.
install_llama() { # <archive> <folder>
  local dir="$TMP/${1%.tgz}"
  mkdir -p "$dir"
  tar xzf "$TMP/$1" -C "$dir" --strip-components 1
  rm -rf "${OUT:?}/$2"
  mkdir -p "$OUT/$2"
  cp -L "$dir/llama-server" "$dir/LICENSE" "$OUT/$2/"
  cp -L "$dir"/libllama-server-impl.dylib "$OUT/$2/"
  local lib
  for lib in "$dir"/lib*.dylib; do
    # libggml.1.dylib yes; libggml.dylib and libggml.1.0.0.dylib are the same file again.
    if [[ "$(basename "$lib")" =~ ^lib[a-z-]+\.[0-9]+\.dylib$ ]]; then cp -L "$lib" "$OUT/$2/"; fi
  done
  chmod 755 "$OUT/$2/llama-server"
}
install_llama arm64.tgz metal
install_llama x64.tgz cpu

# internal/database looks for these two names in the cpu folder.
mkdir -p "$TMP/vec-arm64" "$TMP/vec-x64"
tar xzf "$TMP/vec-arm64.tgz" -C "$TMP/vec-arm64"
tar xzf "$TMP/vec-x64.tgz" -C "$TMP/vec-x64"
cp "$TMP/vec-arm64/vec0.dylib" "$OUT/cpu/vec0-arm64.dylib"
cp "$TMP/vec-x64/vec0.dylib" "$OUT/cpu/vec0-x86_64.dylib"

echo "Done:"
du -sh "$OUT/metal" "$OUT/cpu"

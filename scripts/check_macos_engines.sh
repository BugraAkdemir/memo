#!/usr/bin/env bash
# Prove that the staged macOS engines really work, on a Mac.
#
#   scripts/check_macos_engines.sh <folder with metal/ and cpu/>
#
# 1. Every library a file asks for next to itself (@rpath) is there, for both
#    architectures. A missing one is what made local models impossible on every
#    Mac up to 5.2.0, and nothing noticed.
# 2. The server of this machine's architecture loads a 1 MB model, answers a
#    completion and an embedding request.
# 3. sqlite-vec is a library for the right architecture.
set -euo pipefail

DIR="$(cd "${1:?usage: check_macos_engines.sh <binaries/darwin folder>}" && pwd)"
fail() { echo "::error title=macOS engines::$*"; exit 1; }

for flavor in metal cpu; do
  [ -x "$DIR/$flavor/llama-server" ] || fail "$flavor/llama-server is missing or not executable"
  for file in "$DIR/$flavor"/llama-server "$DIR/$flavor"/lib*.dylib; do
    while read -r wanted; do
      [ -f "$DIR/$flavor/$wanted" ] || fail "$flavor/$(basename "$file") needs $wanted, which is not in the folder"
    done < <(otool -L "$file" | sed -n 's|^[[:space:]]*@rpath/\([^ ]*\) .*|\1|p')
  done
  echo "ok: $flavor has every library it links to"
done
lipo -archs "$DIR/metal/llama-server" | grep -qw arm64 || fail "metal/llama-server is not an arm64 program"
lipo -archs "$DIR/cpu/llama-server" | grep -qw x86_64 || fail "cpu/llama-server is not an x86_64 program"
lipo -archs "$DIR/cpu/vec0-arm64.dylib" | grep -qw arm64 || fail "vec0-arm64.dylib is not an arm64 library"
lipo -archs "$DIR/cpu/vec0-x86_64.dylib" | grep -qw x86_64 || fail "vec0-x86_64.dylib is not an x86_64 library"

if [ "$(uname -m)" = arm64 ]; then flavor=metal; else flavor=cpu; fi
SERVER="$DIR/$flavor/llama-server"
"$SERVER" --version 2>&1 | head -3
if [ "$flavor" = metal ] && arch -x86_64 /usr/bin/true 2>/dev/null; then
  arch -x86_64 "$DIR/cpu/llama-server" --version >/dev/null 2>&1 || fail "the Intel llama-server does not start under Rosetta"
  echo "ok: the Intel server starts too"
fi

TMP="$(mktemp -d)"
MODEL="$TMP/tiny.gguf"
curl -fsSL --retry 5 --retry-delay 5 -o "$MODEL" https://huggingface.co/ggml-org/models/resolve/main/tinyllamas/stories260K.gguf
[ "$(shasum -a 256 "$MODEL" | cut -d' ' -f1)" = 270cba1bd5109f42d03350f60406024560464db173c0e387d91f0426d3bd256d ] || fail "the test model changed upstream"

PORT=18461
# CPU only: the virtual Macs of the build service have no usable GPU. The server
# still has to load the Metal library to start at all.
"$SERVER" -m "$MODEL" --host 127.0.0.1 --port "$PORT" -c 256 -ngl 0 --embeddings --pooling mean >"$TMP/server.log" 2>&1 &
PID=$!
trap 'kill $PID 2>/dev/null || true; rm -rf "$TMP"' EXIT
for _ in $(seq 1 60); do
  curl -fs "http://127.0.0.1:$PORT/health" >/dev/null 2>&1 && break
  kill -0 $PID 2>/dev/null || { tail -40 "$TMP/server.log"; fail "llama-server ended while loading the model"; }
  sleep 1
done
answer="$(curl -fsS "http://127.0.0.1:$PORT/completion" -d '{"prompt":"Once upon a time","n_predict":12}')" || { tail -40 "$TMP/server.log"; fail "no answer from llama-server"; }
echo "$answer" | grep -q '"content"' || fail "unexpected answer: $answer"
curl -fsS "http://127.0.0.1:$PORT/v1/embeddings" -H 'Content-Type: application/json' -d '{"input":"hello"}' | grep -q '"embedding"' || fail "no embedding from llama-server"
echo "ok: a local model answers and embeds on this Mac"

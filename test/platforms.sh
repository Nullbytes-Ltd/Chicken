#!/usr/bin/env bash
# Build cross images on the initiator and inspect the outputs without running them.
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
export XDG_CONFIG_HOME="$tmp/config" XDG_CACHE_HOME="$tmp/cache"
bin/chicken init
sed -i 's/"allow_busy": false/"allow_busy": true/' "$XDG_CONFIG_HOME/chicken/host.json"

check_platform() {
  local name=$1 pattern=$2
  make platform PLATFORM="$name"
  bin/chicken cmake -offline -platform "$name" -o "$tmp/$name.cpp" examples/cmake
  file "$tmp/$name.cpp" | grep -E "$pattern"
  if [[ $name != windows-* ]]; then
    bin/chicken cargo -offline -platform "$name" -o "$tmp/$name.rs" examples/cargo
    file "$tmp/$name.rs" | grep -E "$pattern"
  fi
}
check_platform linux-arm64 'ARM aarch64|ARM64'
check_platform wasi-wasm32 'WebAssembly'
check_platform windows-amd64 'PE32\+.*x86-64'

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
  bin/chicken platforms | grep -Fx "$name"
  bin/chicken cmake -offline -platform "$name" -o "$tmp/$name.cpp" examples/cmake
  file "$tmp/$name.cpp" | grep -E "$pattern"
  if [[ $name != windows-* ]]; then
    bin/chicken cargo -offline -platform "$name" -o "$tmp/$name.rs" examples/cargo
    file "$tmp/$name.rs" | grep -E "$pattern"
  fi
}
# Check every SDK even if a different target fails.
result=0
set +e
while read -r name pattern; do
  (set -e; check_platform "$name" "$pattern") </dev/null
  if [[ $? != 0 ]]; then echo "Failed $name" >&2; result=1; fi
done <<'EOF'
linux-arm64 ARM aarch64|ARM64
wasi-wasm32 WebAssembly
windows-amd64 PE32\+.*x86-64
linux-armv7 ELF 32-bit.*ARM
linux-riscv64 RISC-V
linux-ppc64le PowerPC|Power PC
linux-s390x IBM S/390|IBM S390
EOF
exit "$result"

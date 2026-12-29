#!/usr/bin/env bash
# Run only with the checked-in, trusted examples. Never run arbitrary build
# output in this script. Keys and host policy live in a disposable directory.
set -euo pipefail
umask 077
tmp=$(mktemp -d)
pid=
cleanup() {
  if [[ -n "$pid" ]]; then kill "$pid" 2>/dev/null || true; wait "$pid" || true; fi
  rm -rf -- "$tmp"
}
trap cleanup EXIT
chicken="$PWD/bin/chicken"
export XDG_CONFIG_HOME="$tmp/config"
if [[ $(uname -s) == Darwin ]]; then
  # Never approve the developer's real account profile in a test.
  export HOME="$tmp/owner"
  XDG_CONFIG_HOME="$HOME/Library/Application Support"
fi
"$chicken" init
# CI explicitly permits a busy host. The worker must still check its limits.
sed -i.bak -e 's/"allow_busy": false/"allow_busy": true/' \
  -e 's/"slots": 1/"slots": 2/' -e 's/"cpu_millis": 500/"cpu_millis": 1000/' \
  -e 's/"memory_mib": 768/"memory_mib": 1536/' "$XDG_CONFIG_HOME/chicken/host.json"
if [[ $(uname -s) == Darwin ]]; then
  "$chicken" status | grep 'Isolation strict'
  "$chicken" capabilities | tee "$tmp/offer"
  grep -F '"backend": "macos-xpc"' "$tmp/offer"
  grep -F '"cpu_cap": false' "$tmp/offer"
  for command in build agent; do
    if "$chicken" "$command" >"$tmp/refused" 2>&1; then exit 1; fi
    grep -F 'explicit owner approval' "$tmp/refused" || { cat "$tmp/refused"; exit 1; }
  done
  "$chicken" trust -accept-best-effort-limits
  "$chicken" status | grep 'Isolation trusted'
fi

"$chicken" build -o "$tmp/c" examples/c/main.c examples/c/sum.c examples/c/sum.h
test "$("$tmp/c")" = 42

# Project discovery, nested modules, a build script and a generated header.
mkdir "$tmp/workspace with spaces"
cp -R examples/cargo/{Cargo.toml,arithmetic,build.rs,src} "$tmp/workspace with spaces/"
(cd "$tmp/workspace with spaces" && "$chicken" build -o "$tmp/cargo-local")
test "$("$tmp/cargo-local")" = 21
if [[ $(uname -s) == Darwin ]]; then
  "$chicken" cargo -o "$tmp/cargo-simple" examples/rust
  test "$("$tmp/cargo-simple")" = 42
fi
test ! -e "$tmp/workspace with spaces/Cargo.lock"
test ! -e "$tmp/workspace with spaces/target"
"$chicken" cargo -lib -package arithmetic -o "$tmp/libarithmetic.rlib" examples/cargo
test "$(head -c 7 "$tmp/libarithmetic.rlib")" = '!<arch>'
"$chicken" build -D DEMO_VALUE=12 -o "$tmp/cmake-local" examples/cmake/CMakeLists.txt
test "$("$tmp/cmake-local")" = 24
if "$chicken" cmake -target missing -o "$tmp/cmake-local" examples/cmake >"$tmp/failure.log" 2>&1; then
  echo "Nonexistent CMake target unexpectedly succeeded" >&2
  exit 1
fi
grep -F "no matching executable or library" "$tmp/failure.log"
test "$("$tmp/cmake-local")" = 24
"$chicken" cmake -target arithmetic -o "$tmp/libarithmetic.a" examples/cmake
test "$(head -c 7 "$tmp/libarithmetic.a")" = '!<arch>'

# One ephemeral CA and two identities with separate purposes.
(
 cd "$tmp"
 openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
   -subj /CN=Chicken-test-CA -keyout ca.key -out ca.pem -days 1
 for role in server client; do
   openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
     -keyout "$role.key" -subj "/CN=$role" -out "$role.csr"
   printf 'extendedKeyUsage=%sAuth\n' "$role" > extension
   if [[ "$role" = server ]]; then echo 'subjectAltName=IP:127.0.0.1' >> extension; fi
   openssl x509 -req -in "$role.csr" -CA ca.pem -CAkey ca.key -CAcreateserial \
     -out "$role.pem" -days 1 -extfile extension
 done
)
"$chicken" agent -ca "$tmp/ca.pem" -cert "$tmp/server.pem" -key "$tmp/server.key" &
pid=$!
url=https://127.0.0.1:7443
tls=(-ca "$tmp/ca.pem" -cert "$tmp/client.pem" -key "$tmp/client.key")
for i in {1..50}; do
  kill -0 "$pid"
  if curl --silent --max-time 1 --cacert "$tmp/ca.pem" --cert "$tmp/client.pem" --key "$tmp/client.key" "$url/" >/dev/null; then break; fi
  sleep .2
done
if curl --silent --max-time 3 --cacert "$tmp/ca.pem" "$url/" >/dev/null; then
  echo "Unauthenticated connection succeeded" >&2
  exit 1
fi
"$chicken" build "${tls[@]}" -workers "local,$url" -o "$tmp/hybrid" examples/c/main.c examples/c/sum.c examples/c/sum.h
test "$("$tmp/hybrid")" = 42
"$chicken" build "${tls[@]}" -workers "$url" -o "$tmp/cpp" examples/cpp/main.cpp examples/cpp/answer.cpp
test "$("$tmp/cpp")" = 42
"$chicken" build "${tls[@]}" -workers "$url" -o "$tmp/rust" examples/rust/main.rs examples/rust/math.rs
test "$("$tmp/rust")" = 42
"$chicken" build "${tls[@]}" -workers "$url" -o "$tmp/hello" examples/rust/hello.rs
test "$("$tmp/hello")" = 'Hello from Chicken!'

# Expand a small header to more than 4 MiB in each language. The compiler
# checks every byte, but the object is tiny and does not embed the string.
cp -R examples/cmake "$tmp/large"
{
  printf '#define BLOCK0 "%01024d"\n' 0
  for i in {1..12}; do
    echo "#define BLOCK$i BLOCK$((i-1)) BLOCK$((i-1))"
  done
  echo 'typedef char verify_size[sizeof(BLOCK12) == 4194305 ? 1 : -1];'
} > "$tmp/large/src/expanded.h"
for src in double.c answer.cpp; do
  echo '#include "expanded.h"' >> "$tmp/large/src/$src"
done
"$chicken" cmake "${tls[@]}" -workers "$url" -release -target demo \
  -o "$tmp/cmake-remote" "$tmp/large" 2>&1 | tee "$tmp/cmake.log"
test "$("$tmp/cmake-remote")" = 42
for kind in clang-i clang-ii; do
  grep -F "$url  $kind  " "$tmp/cmake.log" | grep -E 'streamed [4-9][0-9]{6} bytes'
done
echo 'Verified large preprocessed C and C++ units over mutual TLS'
"$chicken" cargo "${tls[@]}" -workers "$url" -features double -target chicken-demo \
  -o "$tmp/cargo-remote" examples/cargo/Cargo.toml 2>&1 | tee "$tmp/cargo.log"
test "$("$tmp/cargo-remote")" = 42
grep -F "$url  cargo-rlib  " "$tmp/cargo.log"
if [[ $(uname -s) == Darwin ]]; then
  source test/macos-cargo.sh
  source test/macos-cc.sh
else
  export XDG_CACHE_HOME="$tmp/cache"
  "$chicken" cargo -o "$tmp/native" examples/cargo-cc
  test "$("$tmp/native")" = 42
  "$chicken" cargo -offline "${tls[@]}" -workers "$url" -o "$tmp/native-remote" examples/cargo-cc 2>&1 | tee "$tmp/native.log"
  test "$("$tmp/native-remote")" = 42
  test "$(grep -Fc "$url  clang-i  unit.i " "$tmp/native.log")" = 1
  test "$(grep -Fc "$url  clang-ii  unit.ii " "$tmp/native.log")" = 2
  echo 'Verified remote Cargo C and C++ objects with offline dependency reuse'
fi
source test/dependencies.sh
if [[ $(uname -s) == Darwin ]]; then
  "$chicken" trust -revoke
  for i in {1..50}; do
    if ! kill -0 "$pid" 2>/dev/null; then break; fi
    sleep .2
  done
  if kill -0 "$pid" 2>/dev/null; then echo 'Agent survived revocation' >&2; exit 1; fi
  wait "$pid"
  pid=
  "$chicken" status | grep 'Isolation strict'

  # A sleeping build command must be terminated by the service deadline.
  # This is still the disposable test policy, after the test agent exited.
  sed -i.bak -e 's/"timeout_seconds": 45/"timeout_seconds": 3/' "$XDG_CONFIG_HOME/chicken/host.json"
  "$chicken" trust -accept-best-effort-limits
  mkdir "$tmp/slow"
  cat > "$tmp/slow/CMakeLists.txt" <<'EOF'
cmake_minimum_required(VERSION 3.24)
project(slow NONE)
execute_process(COMMAND "${CMAKE_COMMAND}" -E sleep 20)
EOF
  if "$chicken" cmake -o "$tmp/timed-out" "$tmp/slow" >"$tmp/deadline" 2>&1; then
    echo "XPC deadline was ignored" >&2
    exit 1
  fi
  grep -F 'runner deadline exceeded' "$tmp/deadline" || { cat "$tmp/deadline"; exit 1; }
  test ! -e "$tmp/timed-out"
  "$chicken" trust -revoke
fi
"$chicken" status
echo "Passed explicit sources, Cargo workspaces and CMake targets with local and remote workers."

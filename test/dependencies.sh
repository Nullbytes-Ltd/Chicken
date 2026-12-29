#!/usr/bin/env bash
# Sourced by smoke.sh. Dependency code is never run on the host.
export XDG_CACHE_HOME="$tmp/cache"
mkdir -p "$tmp/rust-deps/src" "$tmp/cmake-deps"
cat > "$tmp/rust-deps/Cargo.toml" <<'EOF'
[package]
name = "with-itoa"
edition = "2021"
version = "0.1.0"
[dependencies]
itoa = "=1.0.15"
EOF
echo 'fn main() { println!("{}", itoa::Buffer::new().format(42)); }' > "$tmp/rust-deps/src/main.rs"

cat > "$tmp/cmake-deps/CMakeLists.txt" <<'EOF'
cmake_minimum_required(VERSION 3.24)
project(downloads LANGUAGES CXX)
include(FetchContent)
FetchContent_Declare(fmt GIT_REPOSITORY https://github.com/fmtlib/fmt.git GIT_TAG 11.1.4)
FetchContent_MakeAvailable(fmt)
add_executable(with-fmt main.cpp)
target_link_libraries(with-fmt PRIVATE fmt::fmt-header-only)
EOF
cat > "$tmp/cmake-deps/main.cpp" <<'EOF'
#include <fmt/base.h>
static_assert(FMT_VERSION == 110104);
int main() { return 0; }
EOF

for project in rust-deps cmake-deps; do
  out="$tmp/$project.bin"
  if "$chicken" build -offline -o "$out" "$tmp/$project" >"$tmp/missing" 2>&1; then
    echo "expected an offline miss" >&2
    exit 1
  fi
  grep -F 'offline cache miss' "$tmp/missing" || { cat "$tmp/missing"; exit 1; }
  echo "Cold $project"
  time "$chicken" build "${tls[@]}" -workers "$url" -o "$out" "$tmp/$project" 2>&1 | tee "$tmp/cold"
  grep -E 'Dependencies: [1-9][0-9]* downloaded' "$tmp/cold"
  echo "Cache only $project"
  time "$chicken" build -offline "${tls[@]}" -workers "$url" -o "$out.offline" "$tmp/$project" 2>&1 | tee "$tmp/warm"
  grep -E 'Dependencies: 0 downloaded, [1-9][0-9]* cache hits' "$tmp/warm"
  test -s "$out" && test -s "$out.offline"
done
test ! -e "$tmp/rust-deps/Cargo.lock"
# Verify the declared source hash is enforced even for a warm download.
sed -i.bak 's/GIT_REPOSITORY .*11.1.4)/URL https:\/\/github.com\/fmtlib\/fmt\/archive\/11.1.4.tar.gz URL_HASH SHA256=0000000000000000000000000000000000000000000000000000000000000000)/' "$tmp/cmake-deps/CMakeLists.txt"
if "$chicken" build -offline -o "$tmp/rejected" "$tmp/cmake-deps" > "$tmp/hash.log" 2>&1; then
  echo "accepted invalid CMake hash" >&2
  exit 1
fi
grep -iE 'hash mismatch|does not match|incorrect hash' "$tmp/hash.log" || { cat "$tmp/hash.log"; exit 1; }

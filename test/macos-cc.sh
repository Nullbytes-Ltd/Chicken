#!/usr/bin/env bash
# Sourced by smoke.sh. The test agent is listening throughout this test.
native="$tmp/native dependencies"
cp -R examples/cargo-cc "$native"
"$chicken" cargo -o "$tmp/native" "$native"
test "$("$tmp/native")" = 42
test ! -e "$native/Cargo.lock"
test ! -e "$native/target"

# Enforce the package boundary during preprocessing as well as at the ABI.
cat >> "$native/native/base.c" <<'EOF'
#if __has_include("/etc/hosts")
#error "ambient host file visible to Clang"
#endif
EOF
cat >> "$native/build.rs" <<'EOF'
#[link(wasm_import_module = "chicken_cc_v1")]
unsafe extern "C" {
    fn archive(data: *const u8, len: u32, message: *mut u8, capacity: u32) -> u32;
}

fn check_isolation() {
    // Bypass the adapter and ensure the signed helper itself rejects
    // program selection, out-of-package inputs and unapproved options.
    for request in [
        "alt\0c\0file\0native/base.c\0compiler\0/usr/bin/true",
        "alt\0c\0file\0../other.c",
        "alt\0c\0file\0native/base.c\0flag\0-Xclang",
    ] {
        let mut message = [0u8; 4096];
        let n = unsafe {
            archive(request.as_ptr(), request.len() as u32, message.as_mut_ptr(), 4096)
        };
        assert!(n > 0 && n <= 4096);
    }
    assert!(std::process::Command::new("/usr/bin/true").status().is_err());
    assert!(std::net::TcpStream::connect("127.0.0.1:7443").is_err());
    assert!(cc::Build::new().file("native/base.c").compiler("/usr/bin/true").try_compile("alt").is_err());
    assert!(cc::Build::new().file("native/base.c").archiver("/usr/bin/true").try_compile("alt").is_err());
    assert!(cc::Build::new().file("native/base.c").flag("@args").try_compile("alt").is_err());
    assert!(cc::Build::new().file("../outside.c").try_compile("alt").is_err());
    assert!(cc::Build::new().file("native/base.c").include("/").try_compile("alt").is_err());
    assert!(cc::Build::new().file("native/base.c").try_compile("../escape").is_err());
}
EOF
sed -i.bak 's/fn main() {/fn main() { check_isolation();/' "$native/build.rs"
"$chicken" cargo -offline -release "${tls[@]}" -workers "local,$url" -o "$tmp/native-cached" "$native"
test "$("$tmp/native-cached")" = 42
echo 'Verified native C and C++ archives, package confinement and offline cc cache reuse'

# A library dependency can carry both native archives through its rlib.
# The independent Rust dependency is eligible for the authenticated worker.
mixed="$tmp/mixed"
mkdir -p "$mixed/src"
cp -R examples/cargo-cc "$mixed/sys"
cp -R examples/cargo/arithmetic "$mixed/arithmetic"
cat > "$mixed/Cargo.toml" <<'EOF'
[package]
name = "mixed"
version = "1.0.0"
edition = "2021"

[dependencies]
chicken-native = { path = "sys" }
arithmetic = { path = "arithmetic" }
EOF
cat > "$mixed/sys/src/lib.rs" <<'EOF'
extern "C" {
    fn base() -> i32;
    fn answer(x: i32) -> i32;
}
pub fn value() -> i32 {
    unsafe { answer(base()) }
}
EOF
echo 'fn main() { println!("{}", arithmetic::answer(chicken_native::value())); }' > "$mixed/src/main.rs"
"$chicken" cargo -offline "${tls[@]}" -workers "$url" -o "$tmp/mixed-demo" "$mixed" 2>&1 | tee "$tmp/mixed.log"
test "$("$tmp/mixed-demo")" = 42
test "$(grep -Fc "$url  cargo-rlib  " "$tmp/mixed.log")" = 1
test "$(grep -Fc "$url  clang-i  unit.i " "$tmp/mixed.log")" = 1
# Apple libc++ header expansion varies with the selected Xcode release.
# Count both distributed and explicitly oversized C++ units.
cpp_count=$(grep -Fc "$url  clang-ii  unit.ii " "$tmp/mixed.log")
if [[ "$cpp_count" = 1 ]]; then
  grep -F '1 preprocessed unit(s) exceeded 2 MiB' "$tmp/mixed.log"
else
  test "$cpp_count" = 2
fi
echo 'Verified remote C, C++ and Rust objects with local Cargo linking'

# A semantic error passes preprocessing. The agent must report it once,
# with no local retry, archive publication or replacement of the binary.
echo 'int broken(void) { return expected_remote_failure; }' >> "$mixed/sys/native/base.c"
if "$chicken" cargo -offline "${tls[@]}" -workers "$url" -o "$tmp/mixed-demo" "$mixed" > "$tmp/mixed-failed" 2>&1; then
  echo 'Invalid remote C input unexpectedly compiled' >&2
  exit 1
fi
grep -F expected_remote_failure "$tmp/mixed-failed" || { cat "$tmp/mixed-failed"; exit 1; }
test "$(grep -Fc "$url  clang-i  unit.i " "$tmp/mixed-failed")" = 1
test "$("$tmp/mixed-demo")" = 42

echo '#error expected_C_compile_failure' >> "$native/native/base.c"
if "$chicken" cargo -offline -o "$tmp/native" "$native" > "$tmp/native-errors" 2>&1; then
  echo 'Invalid C input unexpectedly compiled' >&2
  exit 1
fi
grep -F expected_C_compile_failure "$tmp/native-errors" || { cat "$tmp/native-errors"; exit 1; }
test "$("$tmp/native")" = 42

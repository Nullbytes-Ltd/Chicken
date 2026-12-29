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
"$chicken" cargo -offline -release -o "$tmp/native-cached" "$native"
test "$("$tmp/native-cached")" = 42
echo 'Verified native C and C++ archives, package confinement and offline cc cache reuse'

echo '#error expected_C_compile_failure' >> "$native/native/base.c"
if "$chicken" cargo -offline -o "$tmp/native" "$native" > "$tmp/native-errors" 2>&1; then
  echo 'Invalid C input unexpectedly compiled' >&2
  exit 1
fi
grep -F expected_C_compile_failure "$tmp/native-errors" || { cat "$tmp/native-errors"; exit 1; }
test "$("$tmp/native")" = 42

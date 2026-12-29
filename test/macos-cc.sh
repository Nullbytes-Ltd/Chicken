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
fn check_isolation() {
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

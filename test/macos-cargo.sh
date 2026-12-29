#!/usr/bin/env bash
# Sourced by smoke.sh with disposable HOME and a live loopback agent.
# Exercise an actual Cargo package using a renamed script and a build dependency.
fixture="$tmp/generator"
mkdir -p "$fixture/src" "$fixture/helper/src"
cat > "$fixture/Cargo.toml" <<'EOF'
[package]
name = "generated-answer"
version = "1.0.0"
edition = "2021"
build = "generate.rs"

[build-dependencies]
helper = { path = "helper" }
EOF
cat > "$fixture/helper/Cargo.toml" <<'EOF'
[package]
name = "helper"
version = "0.1.0"
edition = "2021"
EOF
echo 'pub fn value() -> u32 { 42 }' > "$fixture/helper/src/lib.rs"
cat > "$fixture/generate.rs" <<'EOF'
use std::{env, fs, net::TcpStream, path::PathBuf, process::Command};

fn main() {
    // These checks must run in the interpreter even on a Mac that permits
    // generated native programs. The test agent listens at this address.
    assert!(cfg!(target_os = "wasi"));
    assert_eq!(env::var("CARGO_CFG_TARGET_OS").unwrap(), "macos");
    assert_eq!(env::var("TARGET"), env::var("HOST"));
    assert!(TcpStream::connect("127.0.0.1:7443").is_err());
    assert!(Command::new("/usr/bin/true").status().is_err());
    for name in ["CHICKEN_SCRATCH","CHICKEN_LAUNCHER","PATH","HOME","SDKROOT"] {
        assert!(env::var_os(name).is_none());
    }
    let package = PathBuf::from(env::var_os("CARGO_MANIFEST_DIR").unwrap());
    assert_eq!(fs::read("Cargo.toml").unwrap(), fs::read(package.join("Cargo.toml")).unwrap());
    assert!(fs::write(package.join("unexpected"), b"denied").is_err());
    let out = PathBuf::from(env::var_os("OUT_DIR").unwrap());
    assert!(fs::write(out.join("../unexpected"), b"denied").is_err());
    fs::create_dir(out.join("nested")).unwrap();
    fs::write(out.join("nested/value.rs"), helper::value().to_string()).unwrap();
    println!("cargo:rustc-env=MARKER=generated");
    println!("cargo:rerun-if-changed=generate.rs");
}
EOF
cat > "$fixture/src/main.rs" <<'EOF'
fn main() {
    let n: u32 = include!(concat!(env!("OUT_DIR"), "/nested/value.rs"));
    println!("{} {}", env!("MARKER"), n);
}
EOF
"$chicken" cargo -offline -o "$tmp/generated" "$fixture"
test "$("$tmp/generated")" = 'generated 42'
test ! -e "$fixture/unexpected"
echo 'Verified WASI isolation, build dependencies and generated output'

# No native retries or partial artifacts on guest failure.
echo 'fn main() { panic!("deliberate build failure"); }' > "$fixture/generate.rs"
if "$chicken" cargo -offline -o "$tmp/generated" "$fixture" >"$tmp/failure" 2>&1; then
  echo 'Unexpected success after build script panic' >&2
  exit 1
fi
grep -F 'deliberate build failure' "$tmp/failure" || { cat "$tmp/failure"; exit 1; }
test "$("$tmp/generated")" = 'generated 42'
test ! -e "$fixture/Cargo.lock"
test ! -e "$fixture/target"

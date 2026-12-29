package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the actual toolchain's invocation shape and dependency format.
// Only synthetic source is compiled here. Never run a checkout's build script.
func TestMacCargoArguments(t *testing.T) {
	if os.Getenv("CHICKEN_TEST_MAC_TOOLS") != "1" {
		t.Skip("requires a native Cargo toolchain")
	}
	for _, release := range []bool{false, true} {
		dir := t.TempDir()
		write := func(name, body string, mode os.FileMode) {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), mode); err != nil {
				t.Fatal(err)
			}
		}
		write("Cargo.toml", `[package]
name = "probe"
version = "1.0.0"
edition = "2021"
[lib]
path = "math.rs"
name = "math"
[[bin]]
path = "main.rs"
name = "answer"
`, 0600)
		write("math.rs", "pub fn answer() -> i32 {42}\n", 0600)
		write("main.rs", "fn main(){println!(\"{}\",math::answer());}\n", 0600)
		write("capture", `#!/bin/sh
if [ "$2" = "--crate-name" ] && [ "$3" = math ]; then
  printf '%s\n' "$@" > "$RECORD"
fi
exec "$@"
`, 0700)
		args := []string{"build", "--offline", "--bin", "answer"}
		if release {
			args = append(args, "--release")
		}
		cmd := exec.Command("cargo", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "CARGO_INCREMENTAL=0", "CARGO_TARGET_DIR="+filepath.Join(dir, "target"), "RUSTC_WRAPPER="+filepath.Join(dir, "capture"), "RECORD="+filepath.Join(dir, "args"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("cargo: %v %s", err, out)
		}
		b, err := os.ReadFile(filepath.Join(dir, "args"))
		if err != nil {
			t.Fatal(err)
		}
		argv := strings.Split(strings.TrimSpace(string(b)), "\n")
		p, ok := planRust(argv[1:])
		if !ok {
			t.Errorf("cannot dispatch math library: %q", argv)
			continue
		}
		dep, err := os.ReadFile(filepath.Join(p.out, p.name+p.suffix+".d"))
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("rustc arguments %q, dep-info %q", argv, dep)
	}
}

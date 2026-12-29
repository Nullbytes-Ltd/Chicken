package main

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestClangPlan(t *testing.T) {
	args := []string{"-DVALUE=2", "-I/build/generated", "-std=gnu++20", "-MD", "-MT", "unit.o", "-MF", "unit.d", "-o", "unit.o", "-c", "file.cpp"}
	p, ok := planClang(args)
	if !ok || p.out != "unit.o" || !slices.Equal(p.flags, []string{"-std=gnu++20"}) || !slices.Contains(p.preprocess, "unit.d") || !slices.Contains(p.preprocess, "-DVALUE=2") || slices.Contains(p.preprocess, "-c") {
		t.Fatal(p)
	}
	for _, extra := range []string{"-fplugin=test", "-march=native", "other.cpp", "@args", "-MF"} {
		if _, ok = planClang(append(args, extra)); ok {
			t.Errorf("did not keep %s local", extra)
		}
	}
}

func TestCargoCC(t *testing.T) {
	t.Setenv("CHICKEN_SDK", filepath.Join(t.TempDir(), "SDK with spaces"))
	for _, name := range []string{"clang", "clang++"} {
		suffix := ""
		if runtime.GOOS == "windows" {
			suffix = ".exe"
		}
		driver, ok := cargoCompiler(filepath.Join("bin", "chicken-"+name+suffix))
		if !ok || filepath.Base(driver) != name+suffix {
			t.Fatal(driver)
		}
	}
	for _, name := range []string{"launcher", "chicken-sh", "chicken-rust-link.exe", "chicken-clang-cl"} {
		if _, ok := cargoCompiler(name); ok {
			t.Fatal(name)
		}
	}
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	abi := map[string]string{"linux": "-unknown-linux-gnu", "windows": "-pc-windows-gnu"}[runtime.GOOS]
	if abi == "" || arch == "" {
		return
	}
	t.Setenv("HOST", arch+abi)
	t.Setenv("TARGET", arch+abi)
	args := []string{"-O0", "-ffunction-sections", "-fdata-sections", "-fPIC", "-gdwarf-4", "-fno-omit-frame-pointer", "-mno-omit-leaf-frame-pointer", "--target=" + arch + abi, "-I", "generated", "-DBASE=20", "-std=c++17", "-o", "native.o", "-c", "source.cpp"}
	p, ok := planClang(args)
	if !ok || p.out != "native.o" || len(p.flags) != 8 || !slices.Contains(p.preprocess, "generated") {
		t.Fatal(p)
	}
	for _, flag := range p.flags {
		if strings.HasPrefix(flag, "--target") || strings.HasPrefix(flag, "-D") || strings.HasPrefix(flag, "-I") {
			t.Fatal(flag)
		}
	}
	t.Setenv("TARGET", "wasm32-wasip1")
	if _, ok = planClang(args); ok {
		t.Fatal("cross target silently replaced")
	}
}

func TestRustPlan(t *testing.T) {
	t.Setenv("CHICKEN_RUST_TARGET", "")
	args := strings.Fields("--crate-name example --edition=2021 nested/src/lib.rs --crate-type lib --emit=dep-info,metadata,link -C embed-bitcode=no -C extra-filename=-abcd -C metadata=0123 --out-dir /build/out/debug/deps")
	p, ok := planRust(args)
	if !ok || p.suffix != "-abcd" || !slices.Contains(p.metadata, "--emit=dep-info,metadata") || !slices.Contains(p.flags, "-Cmetadata=0123") {
		t.Fatal(p)
	}
	const lint = "--force-warn=unused_crate_dependencies"
	apple := append(slices.Clone(args), lint)
	p, ok = planRust(append(apple, "-C", "split-debuginfo=unpacked"))
	if !ok || !slices.Contains(p.metadata, lint) || slices.Contains(p.flags, lint) || !slices.Contains(p.flags, "-Csplit-debuginfo=unpacked") {
		t.Fatal(p)
	}
	if _, ok := planRust(append(apple, "-C", "split-debuginfo=unknown")); ok {
		t.Fatal("unrecognized split debug format accepted")
	}
	for _, extra := range []string{"--extern foo=/tmp/foo.rlib", "-C linker=example", "--crate-type proc-macro", "--test", "--print sysroot", "--force-warn=unexpected_cfgs"} {
		if _, ok = planRust(append(args, strings.Fields(extra)...)); ok {
			t.Errorf("did not keep %s local", extra)
		}
	}
	t.Setenv("CHICKEN_RUST_TARGET", "aarch64-unknown-linux-gnu")
	if _, ok := planRust(args); ok {
		t.Fatal("host crate sent to a cross compiler")
	}
	if _, ok := planRust(append(args, "--target", "aarch64-unknown-linux-gnu", "-C", "linker=/usr/local/bin/clang")); !ok {
		t.Fatal("cross library stayed local")
	}
	if _, ok := planRust(append(args, "--target", "x86_64-unknown-linux-gnu")); ok {
		t.Fatal("mismatched target")
	}
}

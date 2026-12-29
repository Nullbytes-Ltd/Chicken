package main

import (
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

func TestRustPlan(t *testing.T) {
	args := strings.Fields("--crate-name example --edition=2021 nested/src/lib.rs --crate-type lib --emit=dep-info,metadata,link -C embed-bitcode=no -C extra-filename=-abcd -C metadata=0123 --out-dir /build/out/debug/deps")
	p, ok := planRust(args)
	if !ok || p.suffix != "-abcd" || !slices.Contains(p.metadata, "--emit=dep-info,metadata") || !slices.Contains(p.flags, "-Cmetadata=0123") {
		t.Fatal(p)
	}
	for _, extra := range []string{"--extern foo=/tmp/foo.rlib", "-C linker=example", "--crate-type proc-macro", "--test", "--print sysroot"} {
		if _, ok = planRust(append(args, strings.Fields(extra)...)); ok {
			t.Errorf("did not keep %s local", extra)
		}
	}
}

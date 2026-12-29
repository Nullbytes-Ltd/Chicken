package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func packet(fields ...string) string { return strings.Join(fields, "\x00") }

func TestNoEnvironmentToolSelection(t *testing.T) {
	for _, name := range []string{"CC", "CXX", "AR", "SDKROOT", "LIBTOOL"} {
		t.Setenv(name, filepath.Join(t.TempDir(), name))
	}
	if _, err := installedTools(); err == nil {
		t.Fatal("unpackaged runner accepted ambient tools")
	}
}

func TestRegistryCC(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CHICKEN_SCRATCH", dir)
	t.Setenv("CARGO_PKG_NAME", "cc")
	t.Setenv("CARGO_PKG_VERSION_MAJOR", "1")
	t.Setenv("CARGO_PKG_VERSION", "1.2.16")
	args := []string{"--crate-name", "cc", "--crate-type", "lib"}
	t.Setenv("CARGO_MANIFEST_DIR", filepath.Join(dir, "cargo", "registry", "src", "chicken-id", "cc-1.2.16"))
	if !isRegistryCC(args) {
		t.Fatal("missed registry build dependency")
	}
	if isRegistryCC([]string{"--crate-name", "another"}) {
		t.Fatal("adapted another crate")
	}
	t.Setenv("CARGO_MANIFEST_DIR", filepath.Join(dir, "src", "cc-1.2.16"))
	if isRegistryCC(args) {
		t.Fatal("adapted a local crate")
	}
}

func TestNativeProtocol(t *testing.T) {
	b := nativeBridge{manifest: filepath.ToSlash(t.TempDir()), out: filepath.ToSlash(t.TempDir())}
	file := b.out + "/generated.cpp"
	data := packet("answer", "cpp", "file", file, "file", "sub/base.cc", "include", b.manifest, "include", b.out, "define", "ANSWER=42", "flag", "-std=c++17", "flag", "-O2", "optional", "-Xclang")
	r, err := b.decode(data)
	if err != nil || !r.cpp || r.name != "answer" || !slices.Equal(r.flags, []string{"-DANSWER=42", "-std=c++17", "-O2"}) ||
		!slices.Equal(r.files, []string{filepath.Join("generated", "generated.cpp"), filepath.Join("package", "sub/base.cc")}) ||
		!slices.Equal(r.includes, []string{"package", "generated"}) {
		t.Fatal(r, err)
	}
}

func TestRejectNativeInputs(t *testing.T) {
	for _, pair := range [][2]string{
		{"file", "../../x.c"}, {"file", "out/../x.c"}, {"file", "thing.o"}, {"file", "input.s"}, {"file", "@args"}, {"file", "-bad\n.c"},
		{"include", "../sibling"}, {"include", "/usr/local"}, {"define", "a b=2"}, {"define", "BAD=1\nNEXT"},
		{"compiler", "clang"}, {"archiver", "ar"}, {"output", "a.o"}, {"env", "PATH=bin"},
		{"flag", "-o"}, {"flag", "-Xclang"}, {"flag", "-load"}, {"flag", "-fplugin=foo"}, {"flag", "--config=foo"},
		{"flag", "-fno-integrated-as"}, {"flag", "-B/tools"}, {"flag", "@args"}, {"flag", "-ivfsoverlay"},
		{"flag", "-I.."}, {"flag", "-include"}, {"flag", "-Lunsafe"}, {"flag", "-Wl,foo"}, {"flag", "-O2 -v"},
	} {
		b := nativeBridge{manifest: t.TempDir(), out: t.TempDir()}
		if _, err := b.decode(packet("safe", "c", "file", "a.c", pair[0], pair[1])); err == nil {
			t.Errorf("accepted %q", pair)
		}
	}
	for _, data := range []string{"", packet("../lib", "c", "file", "f.c"), packet("x", "sh", "file", "f.c"), packet("x", "c", "flag", "-g"), packet("x", "c", "file", "file.cc"), packet("x", "c", "file", "f.c", "flag"), strings.Repeat("x", maxRequest+1)} {
		b := nativeBridge{}
		if _, err := b.decode(data); err == nil {
			t.Fatal("accepted malformed packet")
		}
	}
}

func TestNativeLimits(t *testing.T) {
	b := nativeBridge{}
	single := packet("x", "c", "file", "f.c")
	for i := 0; i < maxArchives; i++ {
		if _, err := b.decode(single); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.decode(single); err == nil {
		t.Fatal("archive budget exceeded")
	}
	b = nativeBridge{units: maxCompiles - 1}
	if _, err := b.decode(single + "\x00file\x00g.c"); err == nil {
		t.Fatal("unit budget exceeded")
	}
}

func TestNativeSnapshotAndPublication(t *testing.T) {
	source := t.TempDir()
	root, err := os.OpenRoot(source)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("a.c", []byte("int i;"), 0600); err != nil {
		t.Fatal(err)
	}
	small := copyBudget{files: 10, bytes: 4}
	if err = small.snapshot(root, filepath.Join(t.TempDir(), "copy")); err == nil {
		t.Fatal("copy budget ignored")
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(t.TempDir(), filepath.Join(source, "link")); err != nil {
			t.Fatal(err)
		}
		budget := copyBudget{files: 10, bytes: 1024}
		if err := budget.snapshot(root, filepath.Join(t.TempDir(), "copy")); err == nil {
			t.Fatal("copied symlink")
		}
	}
	archive := filepath.Join(t.TempDir(), "archive.a")
	if err := os.WriteFile(archive, []byte("invalid bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publish(root, "libx.a", archive); err == nil {
		t.Fatal("published invalid bytes")
	}
	if err := os.WriteFile(archive, []byte("!<arch>\nexample"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publish(root, "libx.a", archive); err != nil {
		t.Fatal(err)
	}
	if err := publish(root, "libx.a", archive); err == nil {
		t.Fatal("overwrote a guest file")
	}
}

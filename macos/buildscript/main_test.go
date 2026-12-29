package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/tetratelabs/wazero/experimental/sys"
)

func TestHostSelection(t *testing.T) {
	script := []string{"--crate-name", "build_script_generate", "--out-dir", "out", "--crate-type", "bin", "--emit=dep-info,link"}
	for _, tc := range []struct {
		name       string
		args       []string
		host, fail bool
	}{
		{"toolchain probe", []string{"--print", "sysroot"}, false, false},
		{"native target", append(slices.Clone(script), "--target", "aarch64-apple-darwin"), false, false},
		{"script", script, true, false},
		{"build dependency", []string{"--out-dir=out", "--crate-type=lib"}, true, false},
		{"procedural macro", []string{"--out-dir=out", "--crate-type=proc-macro"}, false, true},
		{"unknown", []string{"--crate-name=other", "--out-dir=out", "--crate-type=bin"}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host, err := hostUnit(tc.args)
			if host != tc.host || (err != nil) != tc.fail {
				t.Fatal(host, err)
			}
		})
	}
	flags := wasmFlags([]string{"-C", "split-debuginfo=unpacked", "--edition=2021"})
	if !slices.Equal(flags, []string{"--target", wasiTarget, "--edition=2021", "-Cdebuginfo=0"}) {
		t.Fatal(flags)
	}
}

func TestGuestEnvironment(t *testing.T) {
	for _, key := range []string{"OUT_DIR", "CARGO_CFG_TARGET_OS", "CARGO_FEATURE_A", "CARGO_PKG_NAME", "DEP_MYLIB_DATA", "TARGET", "HOST"} {
		if !cargoEnv(key) {
			t.Fatal(key)
		}
	}
	for _, key := range []string{"RUSTC_WRAPPER", "CARGO_HOME", "CHICKEN_LAUNCHER", "PATH", "HOME", "CARGO_REGISTRY_TOKEN", "CARGO_TARGET_DIR", "SDKROOT"} {
		if cargoEnv(key) {
			t.Fatal(key)
		}
	}
}

func TestOutputConfinement(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	if err := os.Mkdir(out, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(out)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	fs := newOutput(root)
	flags := sys.O_WRONLY | sys.O_CREAT | sys.O_TRUNC
	if errno := fs.Mkdir("nested", 0700); errno != 0 {
		t.Fatal(errno)
	}
	f, errno := fs.OpenFile("nested/file", flags, 0600)
	if errno != 0 {
		t.Fatal(errno)
	}
	if n, errno := f.Write([]byte("42")); errno != 0 || n != 2 {
		t.Fatal(n, errno)
	}
	f.Close()
	if errno := fs.Rename("nested/file", "answer"); errno != 0 {
		t.Fatal(errno)
	}
	if b, err := root.ReadFile("answer"); err != nil || string(b) != "42" {
		t.Fatal(string(b), err)
	}
	if errno := fs.Rename("answer", "../leak"); errno == 0 {
		t.Fatal("escaped on rename")
	}
	if _, errno := fs.OpenFile("../leak", flags, 0600); errno == 0 {
		t.Fatal("escaped on write")
	}
	if errno := fs.Symlink("../", "created"); errno == 0 {
		t.Fatal("created symlink")
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(dir, filepath.Join(out, "link")); err != nil {
			t.Fatal(err)
		}
		if _, errno := fs.OpenFile("link/leak", flags, 0600); errno == 0 {
			t.Fatal("escaped through existing symlink")
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "leak")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

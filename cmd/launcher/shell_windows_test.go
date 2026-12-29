package main

import (
	"path/filepath"
	"testing"
)

func TestBuildScriptShellScope(t *testing.T) {
	scratch := t.TempDir()
	if buildScriptShellPath(scratch, []string{"-o"}) != "" || buildScriptShellPath(scratch, nil) != "" {
		t.Fatal("selected a shell path without an output")
	}
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"out/debug/build/dep/abc/out/build_script_build.exe", true},
		{"out/release/build/other/def/out/build_script_custom.exe", true},
		{"src/build_script_build.exe", false},
		{"out/debug/build_script_build.exe", false},
		{"out/debug/build/app/abc/out/main.exe", false},
		{"out/debug/deps/app/abc/out/build_script_build.exe", false},
		{"../out/debug/build/dep/abc/out/build_script_build.exe", false},
	} {
		out := filepath.Join(scratch, tc.path)
		want := ""
		if tc.want {
			want = filepath.Join(filepath.Dir(out), "cmd.exe")
		}
		if got := buildScriptShellPath(scratch, []string{"-o", out}); got != want {
			t.Errorf("%s: selected %q, want %q", tc.path, got, want)
		}
	}
}

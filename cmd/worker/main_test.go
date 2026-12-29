package main

import (
	"slices"
	"testing"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

func TestCrossRust(t *testing.T) {
	for target, linker := range map[string]string{"aarch64-unknown-linux-gnu": "/usr/local/bin/clang", "wasm32-wasip1": "/usr/bin/wasm-ld"} {
		t.Setenv("CHICKEN_RUST_TARGET", target)
		got := command(job.Job{Kind: job.RustStart, Input: job.File{Name: "start.rs"}})
		if !slices.Contains(got, target) || !slices.Contains(got, "-Clinker="+linker) {
			t.Fatal(got)
		}
	}
}

func TestCommands(t *testing.T) {
	t.Setenv("CHICKEN_RUST_TARGET", "")
	for _, test := range []struct {
		j    job.Job
		want []string
	}{
		{job.Job{Kind: job.C, Input: job.File{Name: "a.c"}}, []string{"/usr/local/bin/clang", "-std=c17", "-c", "a.c", "-o", "artifact"}},
		{job.Job{Kind: job.RustLink, Input: job.File{Name: "main.rs"}, Files: []job.File{{Name: "libmath.rlib"}}}, []string{"/usr/bin/rustc", "--edition=2021", "--crate-type=bin", "main.rs", "--extern", "math=libmath.rlib", "-o", "artifact"}},
	} {
		if got := command(test.j); !slices.Equal(got, test.want) {
			t.Errorf("got %v, want %v", got, test.want)
		}
	}
}

package build

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

func TestParallelCompileLocalLink(t *testing.T) {
	p, err := makePlan([]job.File{{Name: "start.c"}, {Name: "shared.h"}, {Name: "lib.cpp"}})
	if err != nil {
		t.Fatal(err)
	}
	// The second lane must run before the first can return.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	second := make(chan struct{})
	lanes := []Worker{
		{"one", func(ctx context.Context, j job.Job) job.Result {
			if j.Kind != job.C || len(j.Files) != 1 {
				t.Error("missing header or wrong operation")
			}
			select {
			case <-ctx.Done():
				return job.Result{Error: "no parallelism"}
			case <-second:
			}
			return job.Result{Data: []byte("first")}
		}},
		{"two", func(ctx context.Context, j job.Job) job.Result {
			if j.Kind != job.CPP || len(j.Files) != 1 {
				t.Error("missing header or wrong operation")
			}
			close(second)
			return job.Result{Data: []byte("second")}
		}},
	}
	link := Worker{"local", func(ctx context.Context, j job.Job) job.Result {
		if j.Kind != job.Link || string(j.Files[0].Data) != "first" || string(j.Files[1].Data) != "second" {
			t.Fatal("link order changed")
		}
		return job.Result{Data: []byte("binary")}
	}}
	out, err := p.execute(ctx, lanes, link, io.Discard)
	if err != nil || string(out) != "binary" {
		t.Fatal(err)
	}
}

func TestRustPlan(t *testing.T) {
	p, err := makePlan([]job.File{{Name: "main.rs"}, {Name: "math.rs"}, {Name: "parser.rs"}})
	if err != nil || len(p.tasks) != 2 || p.link.Kind != job.RustLink || p.link.Input.Name != "main.rs" || p.link.Files[1].Name != "libparser.rlib" {
		t.Fatalf("bad plan %v %v", p, err)
	}
	p, err = makePlan([]job.File{{Name: "hello.rs"}})
	if err != nil || p.tasks[0].Kind != job.Entry || p.link.Kind != job.RustStart {
		t.Fatal("bad entry plan")
	}
	for _, in := range [][]job.File{{{Name: "main.rs"}, {Name: "c.c"}}, {{Name: "x.c"}, {Name: "x.c"}}, {{Name: "x.h"}}} {
		if _, err = makePlan(in); err == nil {
			t.Error("invalid build accepted")
		}
	}
}

func TestFailedBuildPreservesTarget(t *testing.T) {
	dir := t.TempDir()
	input, out := filepath.Join(dir, "main.c"), filepath.Join(dir, "out")
	for _, file := range []string{input, out} {
		if err := os.WriteFile(file, []byte("before"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	fail := Worker{"failed", func(context.Context, job.Job) job.Result { return job.Result{Error: "failed"} }}
	link := Worker{"local", func(context.Context, job.Job) job.Result { t.Fatal("link called"); return job.Result{} }}
	if err := Build(context.Background(), []string{input}, out, []Worker{fail}, link, io.Discard); err == nil {
		t.Fatal("failure lost")
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != "before" {
		t.Fatal("overwrote prior output")
	}
	if _, err := readInputs([]string{input}, input); err == nil {
		t.Fatal("allowed overwriting source")
	}
}

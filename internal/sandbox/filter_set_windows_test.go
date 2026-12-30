package sandbox

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
	"github.com/Nullbytes-Ltd/Chicken/internal/remote"
)

// Exercise the real signed worker independently of the two-slot CLI test.
// Hosted Windows runners may deny native NUL even to a valid installation.
func TestWindowsSignedFXCLimits(t *testing.T) {
	dir := os.Getenv("CHICKEN_TEST_SDK")
	if dir == "" || os.Getenv("CHICKEN_TEST_FXC") != "1" {
		t.Skip("requires staged signed FXC")
	}
	b := windowsBackend{root: dir, policy: pool.Default, offer: strict("windows-lpac", "test", "job-commit")}
	requireProjects(t, &b)
	kind, err := b.ConfigureFilter("signed-fxc", false)
	if err != nil {
		t.Fatal(err)
	}
	if n, m := job.FilterCounts(kind); n != 2 || m != 2 {
		t.Fatal("expected a 2x2 FXC registration", kind)
	}
	const source = "float4 main(): SV_Target { return float4(1,0,0,1); }"
	const metadata = "private\x00data"
	input := func(limit int) job.Job {
		t.Helper()
		wire, size, err := job.JoinFilterFiles([]io.Reader{strings.NewReader(source), strings.NewReader(metadata)},
			[]int64{int64(len(source)), int64(len(metadata))}, b.policy.FilterLimit())
		if err != nil {
			t.Fatal(err)
		}
		j, err := job.StreamFilter(kind, size, limit, wire)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	ctx := context.Background()
	limit := b.policy.FilterLimit()
	if _, err := b.Execute(ctx, 0, input(limit), Services{}); err == nil {
		t.Fatal("FXC ran without worker approval")
	}
	_, err = b.ConfigureFilter("signed-fxc", true)
	if b.offer.WindowsNUL == "private" {
		if err == nil || b.offer.Check("test", kind) == nil {
			t.Fatal("private worker accepted FXC")
		}
		// Check the worker's independent live-token refusal even if an
		// earlier probe had advertised native NUL.
		r, err := job.WorkerInput(input(limit))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := b.invoke(ctx, r, limit, Services{}, kind); err == nil || !strings.Contains(err.Error(), "offline LPAC with native NUL") {
			t.Fatalf("FXC live token check: %v", err)
		}
		t.Log("verified private LPAC refused the signed 2x2 FXC operation at startup and execution")
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	data, err := b.Execute(ctx, 0, input(limit), Services{})
	if err != nil {
		t.Fatal(err)
	}
	files, err := job.FilterOutputs(kind, data)
	if err != nil || !bytes.HasPrefix(files[0], []byte("DXBC")) || !bytes.Contains(files[0], []byte(metadata)) ||
		!bytes.Contains(files[1], []byte("ps_5_0")) {
		t.Fatalf("unexpected FXC results (%d bytes): %v", len(data), err)
	}
	// Each result fits individually. Together with the file table they
	// exceed this reduced allowance by one byte. Reject the entire set.
	data, err = b.Execute(ctx, 0, input(len(data)-1), Services{})
	if err == nil || !strings.Contains(err.Error(), "oversized signed filter file set") || len(data) != 0 {
		t.Fatalf("expected aggregate FXC limit refusal, got %d bytes, %v", len(data), err)
	}
}

// Exercise both project launchers in real LPAC jobs. The relay simulates
// a pair-producing peer so this also runs on hosts denied native NUL.
func TestWindowsProjectFileSets(t *testing.T) {
	dir := os.Getenv("CHICKEN_TEST_SDK")
	if dir == "" || os.Getenv("CHICKEN_TEST_STREAM_TOOL") != "1" {
		t.Skip("requires staged signed filters")
	}
	b := windowsBackend{root: dir, policy: pool.Default, offer: strict("windows-lpac", "test", "job-commit")}
	requireProjects(t, &b)
	kind, err := b.ConfigureFilter("signed-pairs", false)
	if err != nil {
		t.Fatal(err)
	}
	if n, m := job.FilterCounts(kind); n != 2 || m != 2 {
		t.Fatal("wrong file layout", kind)
	}
	if b.offer.WindowsNUL != "native" {
		if _, err := b.ConfigureFilter("signed-pairs", true); err == nil {
			t.Fatal("private agent accepted a file set")
		}
	}
	var calls atomic.Int32
	svc := Services{Filters: map[string]remote.Runner{
		kind: func(_ context.Context, j job.Job) job.Result {
			calls.Add(1)
			var one, two bytes.Buffer
			if j.Kind != kind || j.Input.Name != "" || len(j.Flags) != 0 || len(j.Files) != 0 || j.CopyFilterInputs([]io.Writer{&one, &two}) != nil || one.String() != "a" || two.String() != "bb" {
				return job.Result{Error: "unexpected file contents or metadata"}
			}
			wire, _, err := job.JoinFilterFiles([]io.Reader{strings.NewReader("first"), strings.NewReader("second")}, []int64{5, 6}, j.OutputLimit())
			if err != nil {
				return job.Result{Error: err.Error()}
			}
			data, err := io.ReadAll(wire)
			if err != nil {
				return job.Result{Error: err.Error()}
			}
			return job.Result{Data: data}
		},
	}}
	// Exercise the two-host fixture's device check on the actual local
	// LPAC, including CI machines that cannot serve native NUL filters.
	probe, err := os.ReadFile(filepath.Join("..", "..", "test", "windows-fxc-nul.cmake"))
	if err != nil {
		t.Fatal(err)
	}
	for _, project := range []job.Job{
		{Kind: job.CMake, Project: &job.Options{Jobs: 1, Defines: []string{"EXPECTED_NUL=" + b.offer.WindowsNUL}}, Files: []job.File{
			{Name: "main.c", Data: []byte("int main(void){return 0;}")},
			{Name: "windows-fxc-nul.cmake", Data: probe},
			{Name: "CMakeLists.txt", Data: []byte(`cmake_minimum_required(VERSION 3.25)
project(test LANGUAGES C)
include(windows-fxc-nul.cmake)
file(WRITE "input a" "a")
file(WRITE "input b" "bb")
file(WRITE "out" "original")
execute_process(COMMAND signed-pairs --pair "input b" out "input a" OUT RESULT_VARIABLE status ERROR_VARIABLE message)
file(READ "out" saved)
if(status STREQUAL "0" OR NOT saved STREQUAL "original" OR NOT message MATCHES "distinct")
  message(FATAL_ERROR "duplicate output accepted")
endif()
file(MAKE_DIRECTORY "generated")
execute_process(COMMAND signed-pairs --pair "input b" out "input a" "generated/out 2" COMMAND_ERROR_IS_FATAL ANY)
file(READ "out" one)
file(READ "generated/out 2" two)
if(NOT one STREQUAL "first" OR NOT two STREQUAL "second")
  message(FATAL_ERROR "wrong result set")
endif()
add_executable(test main.c)
`)},
		}},
		{Kind: job.Cargo, Project: &job.Options{Jobs: 1}, Files: []job.File{
			{Name: "Cargo.toml", Data: []byte("[package]\nname=\"filepairs\"\nversion=\"0.1.0\"\nedition=\"2021\"\n")},
			{Name: "src/main.rs", Data: []byte("fn main(){}")},
			{Name: "build.rs", Data: []byte(`use std::{env,fs,path::PathBuf,process::Command};
fn main(){
    let dir = PathBuf::from(env::var_os("OUT_DIR").unwrap());
    fs::write(dir.join("a"),b"a").unwrap();
    fs::write(dir.join("b"),b"bb").unwrap();
    let mut cmd = Command::new("signed-pairs");
    cmd.arg("--pair");
    for name in ["b","out1","a","out2"] {cmd.arg(dir.join(name));}
    assert!(cmd.status().unwrap().success());
    assert_eq!(fs::read(dir.join("out1")).unwrap(),b"first");
    assert_eq!(fs::read(dir.join("out2")).unwrap(),b"second");
}`)},
		}},
	} {
		calls.Store(0)
		out, err := b.Execute(context.Background(), 0, project, svc)
		if err != nil || calls.Load() != 1 || !bytes.HasPrefix(out, []byte("MZ")) {
			t.Fatalf("%s file set: %d calls, %v", project.Kind, calls.Load(), err)
		}
	}
}

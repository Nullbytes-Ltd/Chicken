package sandbox

import (
	"bytes"
	"context"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
	"github.com/Nullbytes-Ltd/Chicken/internal/remote"
)

func TestWindowsSignedFilter(t *testing.T) {
	dir := os.Getenv("CHICKEN_TEST_SDK")
	if dir == "" || os.Getenv("CHICKEN_TEST_STREAM_TOOL") != "1" {
		t.Skip("requires staged signed filter")
	}
	b := windowsBackend{root: dir, policy: pool.Default, offer: strict("windows-lpac", "test", "job-commit")}
	requireProjects(t, &b)
	ctx := context.Background()
	if _, err := b.ConfigureFilter("signed-cmake", false); err == nil {
		t.Fatal("local native-only registration became remotely eligible")
	}
	kind, err := b.ConfigureFilter("signed-sort", false)
	if err != nil {
		t.Fatal(err)
	}
	input := job.Job{Kind: kind, Input: job.File{Name: "stdin", Data: []byte("z\r\na\r\n")}}
	if _, err := b.Execute(ctx, 0, input, Services{}); err == nil {
		t.Fatal("filter ran without host approval")
	}
	_, err = b.ConfigureFilter("signed-sort", true)
	if b.offer.WindowsNUL == "native" {
		if err != nil {
			t.Fatal(err)
		}
		out, err := b.Execute(ctx, 0, input, Services{})
		if err != nil || strings.TrimSpace(string(out)) != "a\r\nz" {
			t.Fatalf("signed filter under native LPAC: %q, %v", out, err)
		}
		t.Log("verified signed filter execution under native LPAC")
	} else {
		if err == nil || b.offer.Check("test", kind) == nil {
			t.Fatal("worker with private streams offered native filter")
		}
		// Even a stale startup probe cannot substitute for the live token.
		r, err := job.WorkerInput(input)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = b.invoke(ctx, r, input.OutputLimit(), Services{}, kind); err == nil || !strings.Contains(err.Error(), "offline LPAC with native NUL") {
			t.Fatalf("live token check: %v", err)
		}
		t.Log("verified private LPAC refused signed filter at startup and execution")
	}

	// Exercise the real launcher and pipe, including on private hosts.
	var calls atomic.Int32
	svc := Services{Filters: map[string]remote.Runner{
		kind: func(_ context.Context, j job.Job) job.Result {
			calls.Add(1)
			if j.Kind != kind || !bytes.Equal(j.Input.Data, input.Input.Data) || j.Validate(false) != nil {
				return job.Result{Error: "unexpected filter input"}
			}
			return job.Result{Data: []byte("from-peer")}
		},
	}}
	for _, project := range []job.Job{
		{Kind: job.CMake, Project: &job.Options{Jobs: 1}, Files: []job.File{
			{Name: "main.c", Data: []byte("int main(void){return 0;}")},
			{Name: "input", Data: input.Input.Data},
			{Name: "CMakeLists.txt", Data: []byte(`cmake_minimum_required(VERSION 3.24)
project(test LANGUAGES C)
if(DEFINED ENV{CHICKEN_DISTRIBUTE})
  message(FATAL_ERROR "filter enabled compiler dispatch")
endif()
execute_process(COMMAND signed-sort /r INPUT_FILE input RESULT_VARIABLE status ERROR_VARIABLE message)
if(status STREQUAL "0" OR NOT message MATCHES "only stdin")
  message(FATAL_ERROR "unexpected argument accepted")
endif()
execute_process(COMMAND signed-sort INPUT_FILE input OUTPUT_VARIABLE out RESULT_VARIABLE status)
if(NOT status STREQUAL "0" OR NOT out STREQUAL "from-peer")
  message(FATAL_ERROR "signed filter failed")
endif()
add_executable(test main.c)
`)},
		}},
		{Kind: job.Cargo, Project: &job.Options{Jobs: 1}, Files: []job.File{
			{Name: "Cargo.toml", Data: []byte("[package]\nname=\"testfilter\"\nversion=\"0.1.0\"\nedition=\"2021\"\n")},
			{Name: "src/main.rs", Data: []byte("fn main(){}")},
			{Name: "build.rs", Data: []byte(`use std::{io::Write,process::{Command,Stdio}};
fn main() {
    assert!(std::env::var_os("CHICKEN_DISTRIBUTE").is_none());
    let mut child = Command::new("signed-sort").stdin(Stdio::piped()).stdout(Stdio::piped()).spawn().unwrap();
    child.stdin.take().unwrap().write_all(b"z\r\na\r\n").unwrap();
    let result = child.wait_with_output().unwrap();
    assert!(result.status.success());
    assert_eq!(result.stdout, b"from-peer");
}`)},
		}},
	} {
		calls.Store(0)
		out, err := b.Execute(ctx, 0, project, svc)
		if err != nil || !bytes.HasPrefix(out, []byte("MZ")) || calls.Load() != 1 {
			t.Fatalf("%s filter calls %d, artifact size %d, err %v", project.Kind, calls.Load(), len(out), err)
		}
	}
}

func TestWindowsSignedFilterFiles(t *testing.T) {
	dir := os.Getenv("CHICKEN_TEST_SDK")
	if dir == "" || os.Getenv("CHICKEN_TEST_STREAM_TOOL") != "1" {
		t.Skip("requires staged signed filters")
	}
	b := windowsBackend{root: dir, policy: pool.Default, offer: strict("windows-lpac", "test", "job-commit")}
	requireProjects(t, &b)
	ctx := context.Background()
	const data = "a\r\nz\r\n"
	var files, reverse string
	for _, name := range []string{"signed-files", "signed-reverse", "signed-large"} {
		kind, err := b.ConfigureFilter(name, false)
		if err != nil || !job.BinaryFilter(kind) {
			t.Fatal(name, kind, err)
		}
		if name == "signed-files" {
			files = kind
		} else if name == "signed-reverse" {
			reverse = kind
		}
		_, err = b.ConfigureFilter(name, true)
		if b.offer.WindowsNUL != "native" {
			if err == nil {
				t.Fatal("private agent accepted a file filter")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		j, err := job.StreamFilter(kind, len(data), job.MaxFilter, strings.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		out, err := b.Execute(ctx, 0, j, Services{})
		want := "z\r\na"
		if name == "signed-large" {
			want = "a\r\nz"
		}
		if err != nil || strings.TrimSpace(string(out)) != want {
			t.Fatalf("%s: %q, %v", name, out, err)
		}
		j, err = job.StreamFilter(kind, len(data), 2, strings.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = b.Execute(ctx, 0, j, Services{}); err == nil {
			t.Fatal("oversized result accepted", name)
		}
	}
	var calls atomic.Int32
	run := func(_ context.Context, j job.Job) job.Result {
		calls.Add(1)
		var body bytes.Buffer
		if (j.Kind != files && j.Kind != reverse) || j.Input.Name != "" || len(j.Flags) != 0 || j.CopySource(&body) != nil || body.String() != data {
			return job.Result{Error: "unexpected stream"}
		}
		return job.Result{Data: []byte("only-from-peer")}
	}
	svc := Services{Filters: map[string]remote.Runner{files: run, reverse: run}}
	project := job.Job{Kind: job.CMake, Project: &job.Options{Jobs: 1}, Files: []job.File{
		{Name: "main.c", Data: []byte("int main(void){return 0;}")},
		{Name: "in file", Data: []byte(data)},
		{Name: "CMakeLists.txt", Data: []byte(`cmake_minimum_required(VERSION 3.24)
project(test LANGUAGES C)
file(WRITE "out file" "unchanged")
execute_process(COMMAND signed-files /X "in file" /O "out file" RESULT_VARIABLE status ERROR_VARIABLE message)
file(READ "out file" after)
if(status STREQUAL "0" OR NOT after STREQUAL "unchanged" OR NOT message MATCHES "approved filter template")
  message(FATAL_ERROR "unapproved arguments changed output")
endif()
execute_process(COMMAND signed-files /R "in file" /O "out file" COMMAND_ERROR_IS_FATAL ANY)
file(READ "out file" after)
if(NOT after STREQUAL "only-from-peer")
  message(FATAL_ERROR "wrong file contents")
endif()
execute_process(COMMAND signed-reverse /R INPUT_FILE "in file" OUTPUT_VARIABLE reply COMMAND_ERROR_IS_FATAL ANY)
if(NOT reply STREQUAL "only-from-peer")
  message(FATAL_ERROR "wrong stdin result")
endif()
add_executable(test main.c)
`)},
	}}
	out, err := b.Execute(ctx, 0, project, svc)
	if err != nil || !bytes.HasPrefix(out, []byte("MZ")) || calls.Load() != 2 {
		t.Fatalf("signed file relay: %d calls, %v", calls.Load(), err)
	}
	cargo := job.Job{Kind: job.Cargo, Project: &job.Options{Jobs: 1}, Files: []job.File{
		{Name: "Cargo.toml", Data: []byte("[package]\nname=\"filefilter\"\nversion=\"0.1.0\"\nedition=\"2021\"\n")},
		{Name: "src/main.rs", Data: []byte("fn main(){}")},
		{Name: "build.rs", Data: []byte(`use std::{env,fs,path::PathBuf,process::Command};
fn main(){
    let dir = PathBuf::from(env::var_os("OUT_DIR").unwrap());
    let input = dir.join("generated input");
    let output = dir.join("result");
    fs::write(&input, b"a\r\nz\r\n").unwrap();
    assert!(Command::new("signed-files").arg("/R").arg(input).arg("/O").arg(&output).status().unwrap().success());
    assert_eq!(fs::read(output).unwrap(), b"only-from-peer");
}`)},
	}}
	out, err = b.Execute(ctx, 0, cargo, svc)
	if err != nil || !bytes.HasPrefix(out, []byte("MZ")) || calls.Load() != 3 {
		t.Fatalf("Cargo signed file relay: %d calls, %v", calls.Load(), err)
	}
}

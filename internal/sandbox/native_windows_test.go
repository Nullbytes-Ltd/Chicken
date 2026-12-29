package sandbox

import (
	"bytes"
	"context"
	"debug/pe"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Nullbytes-Ltd/Chicken/internal/deps"
	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
)

func TestWindowsProjectCapabilities(t *testing.T) {
	b := windowsBackend{root: t.TempDir(), offer: strict("windows-lpac", "test", "job-commit")}
	bin := filepath.Join(b.root, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cmake.exe", "ninja.exe", "rustc.exe", "chicken-rust-link.exe", "chicken-cargo.exe", "chicken-clang.exe", "chicken-clang++.exe", "chick-io.dll", "build-script.a"} {
		if err := os.WriteFile(filepath.Join(bin, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(probe string, cargo, cmake bool) {
		t.Helper()
		if err := b.applyProbe(probe); err != nil {
			t.Fatal(err)
		}
		for kind, want := range map[string]bool{job.Cargo: cargo, job.CMake: cmake, job.PreC: true, job.PreCPP: true, job.CargoLib: true} {
			if (b.offer.Check("test", kind) == nil) != want {
				t.Fatalf("probe %q: %s support should be %t", probe, kind, want)
			}
		}
	}
	check("strict-v2 cargo cmake", true, true)
	check("strict-v2 cmake", false, true)
	check("strict-v2 cargo", true, false)
	check("strict-v2", false, false)
	check("strict-no-nul", false, false)
	if err := b.applyProbe("strict-v2 cargo unexpected"); err == nil {
		t.Fatal("accepted malformed probe")
	}
	if err := os.Remove(filepath.Join(bin, "build-script.a")); err != nil {
		t.Fatal(err)
	}
	check("strict-v2 cargo cmake", false, true)
}

func TestWindowsIsolation(t *testing.T) {
	dir := os.Getenv("CHICKEN_TEST_SDK")
	if dir == "" {
		t.Skip("requires staged worker")
	}
	b := windowsBackend{root: dir, policy: pool.Default}
	data, err := b.invoke(context.Background(), nil, 0, Services{})
	if err != nil || string(data) != "strict-v2 cargo cmake" {
		t.Fatalf("probe: %q, %v", data, err)
	}
	b.offer = strict("windows-lpac", "test", "job-commit")
	if err := b.probe(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{job.CMake, job.Cargo} {
		if b.offer.Check("test", kind) != nil {
			t.Fatalf("%s offered incorrectly under %q", kind, data)
		}
	}
	if b.offer.Check("test", job.C) != nil {
		t.Fatal("missing C support")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := b.invoke(ctx, nil, 0, Services{}); err == nil {
		t.Fatal("cancelled job ran")
	}
}

func requireProjects(t *testing.T, b *windowsBackend) {
	t.Helper()
	if err := b.probe(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{job.Cargo, job.CMake} {
		if err := b.offer.Check("test", kind); err != nil {
			t.Fatalf("required %s project support: %v", kind, err)
		}
	}
}

func TestWindowsCompile(t *testing.T) {
	dir := os.Getenv("CHICKEN_TEST_SDK")
	if dir == "" {
		t.Skip("requires staged SDK")
	}
	b := windowsBackend{root: dir, policy: pool.Default, offer: strict("windows-lpac", "test", "job-commit")}
	j := job.Job{Kind: job.C, Input: job.File{Name: "a.c", Data: []byte("int main(void){return 0;}")}}
	data, err := b.Execute(context.Background(), 0, j, Services{})
	if err != nil || len(data) < 16 {
		t.Fatalf("compile: %d bytes, %v", len(data), err)
	}
	data, err = b.Execute(context.Background(), 0, job.Job{Kind: job.Link, Files: []job.File{{Name: "unit0.o", Data: data}}}, Services{})
	if err != nil || !bytes.HasPrefix(data, []byte("MZ")) {
		t.Fatalf("link: %d bytes, %v", len(data), err)
	}
}

// Compile-only workers need no Cargo or NUL permission for streamed units.
func TestWindowsLargeUnit(t *testing.T) {
	dir := os.Getenv("CHICKEN_TEST_SDK")
	if dir == "" {
		t.Skip("requires staged SDK")
	}
	b := windowsBackend{root: dir, policy: pool.Default, offer: strict("windows-lpac", "test", "job-commit")}
	for _, kind := range []string{job.PreC, job.PreCPP} {
		src := append(bytes.Repeat([]byte(" "), 3<<20), []byte("int answer(void){return 42;}\n")...)
		j, err := job.StreamUnit(kind, nil, len(src), bytes.NewReader(src))
		if err != nil {
			t.Fatal(err)
		}
		out, err := b.Execute(context.Background(), 0, j, Services{})
		if err != nil || len(out) < 16 {
			t.Fatalf("%s streamed object: %d bytes, %v", kind, len(out), err)
		}
	}
}
func TestWindowsRust(t *testing.T) {
	dir := os.Getenv("CHICKEN_TEST_SDK")
	if dir == "" {
		t.Skip("requires staged SDK")
	}
	b := windowsBackend{root: dir, policy: pool.Default, offer: strict("windows-lpac", "test", "job-commit")}
	j := job.Job{Kind: job.Entry, Input: job.File{Name: "main.rs", Data: []byte("fn main(){println!(\"hi\");}")}}
	data, err := b.Execute(context.Background(), 0, j, Services{})
	if err != nil || len(data) < 16 {
		t.Fatalf("compile: %d bytes, %v", len(data), err)
	}
	data, err = b.Execute(context.Background(), 0, job.Job{Kind: job.RustStart, Files: []job.File{{Name: "libchicken_entry.rlib", Data: data}}}, Services{})
	if err != nil || !bytes.HasPrefix(data, []byte("MZ")) {
		t.Fatalf("link: %d bytes, %v", len(data), err)
	}
}

func TestWindowsRegistry(t *testing.T) {
	dir := os.Getenv("CHICKEN_TEST_SDK")
	if dir == "" {
		t.Skip("requires staged SDK")
	}
	b := windowsBackend{root: dir, policy: pool.Default, offer: strict("windows-lpac", "test", "job-commit")}
	requireProjects(t, &b)
	j := job.Job{Kind: job.Cargo, Project: &job.Options{Jobs: 1}, Files: []job.File{
		{Name: "Cargo.toml", Data: []byte("[package]\nname=\"demo\"\nversion=\"0.1.0\"\nedition=\"2021\"\n[dependencies]\nitoa=\"=1.0.15\"\n")},
		{Name: "src/main.rs", Data: []byte("fn main(){println!(\"{}\",itoa::Buffer::new().format(42));}")},
	}}
	cacheDir := t.TempDir()
	for _, offline := range []bool{false, true} {
		cache, err := deps.Open(cacheDir, offline, false)
		if err != nil {
			t.Fatal(err)
		}
		data, err := b.Execute(context.Background(), 0, j, Services{Dependencies: cache})
		cache.Close()
		if err != nil || !bytes.HasPrefix(data, []byte("MZ")) {
			t.Fatalf("registry build: %d bytes, %v", len(data), err)
		}
	}
}

func TestWindowsProjects(t *testing.T) {
	dir := os.Getenv("CHICKEN_TEST_SDK")
	if dir == "" {
		t.Skip("requires staged SDK")
	}
	b := windowsBackend{root: dir, policy: pool.Default, offer: strict("windows-lpac", "test", "job-commit")}
	requireProjects(t, &b)
	for _, kind := range []string{job.CMake, job.Cargo} {
		t.Run(kind, func(t *testing.T) {
			files := []job.File{
				{Name: "CMakeLists.txt", Data: []byte(`cmake_minimum_required(VERSION 3.24)
project(demo LANGUAGES C CXX)
add_library(answer STATIC answer.c)
add_executable(demo main.cpp)
target_link_libraries(demo PRIVATE answer)
`)},
				{Name: "answer.c", Data: []byte("int answer(void){return 42;}")},
				{Name: "main.cpp", Data: []byte(`extern "C" int answer(); int main(){return answer()!=42;}`)},
			}
			if kind == job.Cargo {
				files = []job.File{{Name: "Cargo.toml", Data: []byte("[package]\nname=\"demo\"\nversion=\"0.1.0\"\nedition=\"2021\"\n")}, {Name: "src/main.rs", Data: []byte("fn main(){}")}}
			}
			j := job.Job{Kind: kind, Project: &job.Options{Jobs: 1}, Files: files}
			var relayed atomic.Int32
			data, err := b.Execute(context.Background(), 0, j, Services{Dependencies: http.NotFoundHandler(), Relay: func(ctx context.Context, u job.Job) job.Result {
				relayed.Add(1)
				return job.Result{}
			}})
			if err != nil || !bytes.HasPrefix(data, []byte("MZ")) {
				t.Fatalf("project: %d bytes, %v", len(data), err)
			}
			if kind == job.CMake && relayed.Load() != 2 {
				t.Fatalf("expected C and C++ dispatch, got %d jobs", relayed.Load())
			}
		})
	}
}

func TestWindowsCargoCC(t *testing.T) {
	dir := os.Getenv("CHICKEN_TEST_SDK")
	if dir == "" {
		t.Skip("requires staged SDK")
	}
	b := windowsBackend{root: dir, policy: pool.Default, offer: strict("windows-lpac", "test", "job-commit")}
	requireProjects(t, &b)
	cache, err := deps.Open(t.TempDir(), false, false)
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	j := job.Job{Kind: job.Cargo, Project: &job.Options{Jobs: 1}, Files: []job.File{
		{Name: "Cargo.toml", Data: []byte("[package]\nname=\"native-demo\"\nversion=\"1.0.0\"\nedition=\"2021\"\n[build-dependencies]\ncc=\"1\"\n")},
		{Name: "build.rs", Data: []byte(`fn main() {
			cc::Build::new().file("a.c").compile("first");
			cc::Build::new().cpp(true).cpp_link_stdlib(None).file("b.cpp").compile("second");
		}`)},
		{Name: "a.c", Data: []byte("int first(void){return 21;}")},
		{Name: "b.cpp", Data: []byte(`extern "C" int second(int x){return x*2;}`)},
		{Name: "src/main.rs", Data: []byte(`extern "C" {fn first()->i32; fn second(x:i32)->i32;}
			fn main(){assert_eq!(unsafe{second(first())},42);}`)},
	}}
	var c, cpp atomic.Int32
	data, err := b.Execute(context.Background(), 0, j, Services{Dependencies: cache, Relay: func(ctx context.Context, u job.Job) job.Result {
		switch u.Kind {
		case job.PreC:
			c.Add(1)
		case job.PreCPP:
			cpp.Add(1)
		}
		// Choose a local lane. This still requires the cc wrappers to
		// preprocess and submit both units through the private pipe.
		return job.Result{}
	}})
	if err != nil || c.Load() != 1 || cpp.Load() != 1 || !bytes.HasPrefix(data, []byte("MZ")) {
		t.Fatalf("Windows cc dispatch: C=%d C++=%d error=%v", c.Load(), cpp.Load(), err)
	}
}

// Exercise the real child handles even on Windows versions where LPAC
// already has native NUL access. The child writes much more than the pipe
// buffer. Its output must be discarded without buffering it in the broker.
func TestWindowsCargoChildStreams(t *testing.T) {
	dir := os.Getenv("CHICKEN_TEST_SDK")
	if dir == "" {
		t.Skip("requires staged SDK")
	}
	b := windowsBackend{root: dir, policy: pool.Default, offer: strict("windows-lpac", "test", "job-commit")}
	requireProjects(t, &b)
	j := job.Job{Kind: job.Cargo, Project: &job.Options{Jobs: 1}, Files: []job.File{
		{Name: "Cargo.toml", Data: []byte("[package]\nname=\"streams\"\nversion=\"1.0.0\"\nedition=\"2021\"\n")},
		{Name: "src/main.rs", Data: []byte("fn main(){}")},
		{Name: "build.rs", Data: []byte(`
use std::{env, io::{self, Read, Write}, process::{Command, Stdio}};
use std::os::windows::io::AsRawHandle;
extern "system" { fn GetFileType(h: *mut std::ffi::c_void) -> u32; }
fn main() {
    if env::args().nth(1).as_deref()==Some("child") {
        for h in [io::stdin().as_raw_handle(), io::stdout().as_raw_handle(), io::stderr().as_raw_handle()] {
            if unsafe { GetFileType(h) } != 3 { std::process::exit(41); }
        }
        assert_eq!(io::stdin().read(&mut [0u8; 1]).unwrap(),0);
        for _ in 0..64 {
            io::stdout().write_all(&[1; 4096]).unwrap();
            io::stderr().write_all(&[2; 4096]).unwrap();
        }
        return;
    }
    let status=Command::new(env::current_exe().unwrap()).arg("child")
        .stdin(Stdio::null()).stdout(Stdio::null()).stderr(Stdio::null()).status().unwrap();
    assert!(status.success(), "child status {status}");
}`)},
	}}
	data, err := b.Execute(context.Background(), 0, j, Services{Dependencies: http.NotFoundHandler()})
	if err != nil {
		t.Fatal(err)
	}
	exe, err := pe.NewFile(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer exe.Close()
	syms, err := exe.ImportedSymbols()
	if err != nil || len(syms) == 0 {
		t.Fatalf("missing application imports: %v", err)
	}
	for _, s := range syms {
		if strings.HasSuffix(strings.ToLower(s), ":chick-io.dll") {
			t.Fatalf("SDK dependency leaked into final executable: %s", s)
		}
	}
}

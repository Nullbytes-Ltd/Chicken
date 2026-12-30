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
	check("strict-v2", false, false)
	check("strict-v2 cargo", true, false)
	check("strict-v3 native cargo cmake", true, true)
	if b.offer.CheckNativeNUL() != nil {
		t.Fatal("did not expose verified device access")
	}
	check("strict-v3 private cargo cmake", true, true)
	if b.offer.CheckNativeNUL() == nil {
		t.Fatal("accepted private streams as device access")
	}
	project := job.Job{Kind: job.CMake, Project: &job.Options{Jobs: 1, RequireNativeNUL: true},
		Files: []job.File{{Name: "CMakeLists.txt", Data: []byte("project(test)")}}}
	if _, err := b.Execute(context.Background(), 0, project, Services{}); err == nil || !strings.Contains(err.Error(), "requires native Windows NUL") {
		t.Fatalf("native project did not stop at preflight: %v", err)
	}
	if err := b.applyProbe("strict-v3 unknown cargo cmake"); err == nil {
		t.Fatal("accepted invalid device mode")
	}
	check("strict-no-nul", false, false)
	if b.offer.WindowsNUL != "" {
		t.Fatal("stale device probe")
	}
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
	data, err := b.invoke(context.Background(), nil, 0, Services{}, "")
	t.Logf("LPAC probe %q", data)
	if err != nil || (string(data) != "strict-v3 native cargo cmake" && string(data) != "strict-v3 private cargo cmake") {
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
	if _, err := b.invoke(ctx, nil, 0, Services{}, ""); err == nil {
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

func TestWindowsPrecompiledTool(t *testing.T) {
	dir := os.Getenv("CHICKEN_TEST_SDK")
	if dir == "" || os.Getenv("CHICKEN_TEST_STREAM_TOOL") != "1" {
		t.Skip("requires staged stream fixture")
	}
	b := windowsBackend{root: dir, policy: pool.Default, offer: strict("windows-lpac", "test", "job-commit")}
	requireProjects(t, &b)
	j := job.Job{Kind: job.CMake, Project: &job.Options{Jobs: 1}, Files: []job.File{
		{Name: "CMakeLists.txt", Data: []byte(`cmake_minimum_required(VERSION 3.24)
project(test LANGUAGES C)
execute_process(COMMAND stream-fixture -i NUL --output=NuL NUL "with spaces & more"
  WORKING_DIRECTORY "$ENV{TEMP}" OUTPUT_VARIABLE out OUTPUT_STRIP_TRAILING_WHITESPACE
  RESULT_VARIABLE status)
if(NOT status STREQUAL "17" OR NOT out STREQUAL "unchanged")
  message(FATAL_ERROR "precompiled tool failed: ${status} ${out}")
endif()
execute_process(COMMAND direct-fixture
  WORKING_DIRECTORY "$ENV{TEMP}" OUTPUT_VARIABLE out OUTPUT_STRIP_TRAILING_WHITESPACE
  RESULT_VARIABLE status)
if(NOT status STREQUAL "27" OR NOT out STREQUAL "direct")
  message(FATAL_ERROR "hard-coded NUL failed: ${status} ${out}")
endif()
execute_process(COMMAND runtime-private WORKING_DIRECTORY "$ENV{TEMP}"
                OUTPUT_VARIABLE out OUTPUT_STRIP_TRAILING_WHITESPACE RESULT_VARIABLE status)
if(NOT status STREQUAL "0" OR NOT out STREQUAL "private")
  message(FATAL_ERROR "runtime path setting failed: ${status} ${out}")
endif()
file(TO_NATIVE_PATH "$ENV{SystemRoot}/System32/cmd.exe" real_cmd)
file(WRITE "$ENV{TEMP}/configured.cmd" "@echo off\r\necho quiet >\"%VENDOR_NULL_DEVICE%\" && echo private\r\n")
execute_process(COMMAND signed-configured -E env "${real_cmd}" /d /c configured.cmd
                WORKING_DIRECTORY "$ENV{TEMP}" OUTPUT_VARIABLE out
                OUTPUT_STRIP_TRAILING_WHITESPACE RESULT_VARIABLE status)
if(NOT status STREQUAL "0" OR NOT out STREQUAL "private")
  message(FATAL_ERROR "unmodified signed tool did not use private stream: ${status} ${out}")
endif()
file(WRITE "$ENV{TEMP}/signed.cmd" "@echo off\r\necho quiet >NUL && echo native\r\n")
foreach(tool IN ITEMS runtime-native signed-cmake)
  set(args)
  if(tool STREQUAL "signed-cmake")
    set(args -E env "${real_cmd}" /d /c signed.cmd)
  endif()
  execute_process(COMMAND ${tool} ${args} WORKING_DIRECTORY "$ENV{TEMP}"
                  OUTPUT_VARIABLE out OUTPUT_STRIP_TRAILING_WHITESPACE
                  ERROR_VARIABLE err RESULT_VARIABLE status)
  if("$ENV{CHICKEN_WINDOWS_NUL}" STREQUAL "native")
    if(NOT status STREQUAL "0" OR NOT out STREQUAL "native")
      message(FATAL_ERROR "native ${tool}: ${status} ${out} ${err}")
    endif()
  elseif(status STREQUAL "0" OR NOT err MATCHES "requires native Windows NUL")
    message(FATAL_ERROR "native-only tool was not rejected: ${tool} ${err}")
  endif()
endforeach()
add_executable(test main.c)
`)},
		{Name: "main.c", Data: []byte("int main(void){return 0;}")},
	}}
	j.Project.RequireNativeNUL = b.offer.WindowsNUL == "native"
	data, err := b.Execute(context.Background(), 0, j, Services{Dependencies: http.NotFoundHandler()})
	if err != nil || !bytes.HasPrefix(data, []byte("MZ")) {
		t.Fatalf("tool: %d bytes, %v", len(data), err)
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
execute_process(COMMAND "$ENV{ComSpec}" /D /C "echo ignored >NUL"
                OUTPUT_VARIABLE captured RESULT_VARIABLE status)
if(NOT status STREQUAL "0" OR NOT captured STREQUAL "")
  message(FATAL_ERROR "null redirection failed, result ${status}")
endif()
execute_process(COMMAND "${CMAKE_C_COMPILER}" -E "${CMAKE_SOURCE_DIR}/answer.c" -o "$ENV{CHICKEN_NUL}"
                OUTPUT_VARIABLE captured RESULT_VARIABLE status)
if(NOT status STREQUAL "0" OR NOT captured STREQUAL "")
  message(FATAL_ERROR "Clang output path failed, result ${status}")
endif()
file(WRITE "${CMAKE_BINARY_DIR}/generated.bat" "@echo off\r\ntype NUL >empty || exit /b 31\r\necho muted >>NUL && echo generated\r\n")
execute_process(COMMAND "$ENV{ComSpec}" /d /c generated.bat
                WORKING_DIRECTORY "${CMAKE_BINARY_DIR}"
                OUTPUT_VARIABLE captured OUTPUT_STRIP_TRAILING_WHITESPACE RESULT_VARIABLE status)
if(NOT status STREQUAL "0" OR NOT captured STREQUAL "generated")
  message(FATAL_ERROR "generated batch failed, result ${status}")
endif()
file(WRITE "${CMAKE_BINARY_DIR}/raw.cmd" "@echo off\r\necho quiet <NUL >>NUL 2>&1 || exit /b 31\r\necho bypass\r\n")
execute_process(COMMAND "$ENV{CHICKEN_PREPARE_BATCH}" "${CMAKE_BINARY_DIR}/raw.cmd"
                OUTPUT_VARIABLE prepared OUTPUT_STRIP_TRAILING_WHITESPACE COMMAND_ERROR_IS_FATAL ANY)
file(TO_NATIVE_PATH "$ENV{SystemRoot}/System32/cmd.exe" real_cmd)
foreach(path IN ITEMS "${prepared}" "${CMAKE_BINARY_DIR}/raw.cmd")
  if(NOT "$ENV{CHICKEN_WINDOWS_NUL}" STREQUAL "native" AND path STREQUAL "${CMAKE_BINARY_DIR}/raw.cmd")
    continue()
  endif()
  file(TO_NATIVE_PATH "${path}" native_path)
  execute_process(COMMAND "${real_cmd}" /d /c call "${native_path}"
                  WORKING_DIRECTORY "${CMAKE_BINARY_DIR}" OUTPUT_VARIABLE captured
                  OUTPUT_STRIP_TRAILING_WHITESPACE RESULT_VARIABLE status)
  if(NOT status STREQUAL "0" OR NOT captured STREQUAL "bypass")
    message(FATAL_ERROR "direct System32 batch failed for ${native_path}, result ${status} ${captured}")
  endif()
endforeach()
file(READ "${CMAKE_BINARY_DIR}/raw.cmd" original)
if(NOT original MATCHES ">>NUL")
  message(FATAL_ERROR "generator's file changed")
endif()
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

// A dependency's own build script opens the device directly. Check that
// even hosts which permit native NUL exercise the private stream instead.
func TestWindowsDependencyNUL(t *testing.T) {
	dir := os.Getenv("CHICKEN_TEST_SDK")
	if dir == "" {
		t.Skip("requires staged SDK")
	}
	b := windowsBackend{root: dir, policy: pool.Default, offer: strict("windows-lpac", "test", "job-commit")}
	requireProjects(t, &b)
	j := job.Job{Kind: job.Cargo, Project: &job.Options{Jobs: 1}, Files: []job.File{
		{Name: "Cargo.toml", Data: []byte("[package]\nname=\"app\"\nversion=\"1.0.0\"\nedition=\"2021\"\n[dependencies]\nvendor={path=\"vendor\"}\n")},
		{Name: "src/main.rs", Data: []byte("fn main(){vendor::check();}")},
		{Name: "vendor/Cargo.toml", Data: []byte("[package]\nname=\"vendor\"\nversion=\"1.0.0\"\nedition=\"2021\"\n")},
		{Name: "vendor/src/lib.rs", Data: []byte("pub fn check(){assert_eq!(env!(\"NULL_TEST\"),\"ok\");}")},
		{Name: "vendor/check.CmD", Data: []byte(`@echo off
setlocal EnableDelayedExpansion
set "msg=visible"
for %%i in (one two three) do (
    if "%%i"=="two" (
        echo discard >>"NUL" 2>&1
    ) else (
        >NUL echo ignored
    )
    call inner.bat || exit /b 31
)
(echo more & echo discarded) >NUL 2>&1
echo input | findstr input >NUL || exit /b 33
type NUL >empty || exit /b 34
copy NUL other >NUL || exit /b 35
echo !msg!
echo ^>NUL
exit /b 23
`)},
		{Name: "vendor/inner.bat", Data: []byte("@echo off\r\necho ignore <NUL 2>NUL >NUL && exit /b 0\r\nexit /b 32\r\n")},
		{Name: "vendor/build.rs", Data: []byte(`
use std::{fs::{self, File, OpenOptions}, io::{Read, Write}, os::windows::io::{AsRawHandle, FromRawHandle}};
use std::ffi::c_void;
extern "system" {
    fn GetFileType(h: *mut c_void) -> u32;
    fn GetHandleInformation(h: *mut c_void, flags: *mut u32) -> i32;
    fn CreateFileA(path: *const u8, access:u32, share:u32, sa:*mut c_void,
                   mode:u32, flags:u32, template:*mut c_void) -> *mut c_void;
}
fn private(f:&File) {
    let mut flags=0;
    unsafe {
        assert_eq!(GetFileType(f.as_raw_handle()),3,"expected private pipe");
        assert_ne!(GetHandleInformation(f.as_raw_handle(),&mut flags),0);
    }
    assert_eq!(flags & 1,0,"direct open must not be inheritable");
}
fn main() {
    let mut input=File::open("NUL").unwrap();
    private(&input);
    assert_eq!(input.read(&mut [0;16]).unwrap(),0);
    assert!(input.write(b"wrong direction").is_err());
    let mut out=File::create("nul").unwrap();
    private(&out);
    assert!(out.read(&mut [0;8]).is_err());
    out.write_all(&[7; 128*1024]).unwrap();
    let mut append=OpenOptions::new().append(true).create(true).open("NuL").unwrap();
    private(&append);
    append.write_all(b"ignored").unwrap();
    for path in [r"\\.\NUL",r"\\?\NUL","NuL"] {
        let mut f=OpenOptions::new().read(true).write(true).open(path).unwrap();
        private(&f);
        for _ in 0..4 {
            f.write_all(b"discard").unwrap();
            assert_eq!(f.read(&mut [0;1]).unwrap(),0);
        }
    }
    let null=std::ptr::null_mut();
    let pipe=std::env::var("CHICKEN_NUL").unwrap();
    assert!(pipe.starts_with(r"\\.\pipe\LOCAL\ck-"));
    // Exhaust the fixed pool before any client closes. A busy pool must
    // reject a 33rd open instead of allocating more resources.
    let mut clients:Vec<_>=(0..32).map(|_| File::open(&pipe).unwrap()).collect();
    assert_eq!(File::open(&pipe).unwrap_err().raw_os_error(),Some(231));
    for f in &mut clients {assert_eq!(f.read(&mut [0;16]).unwrap(),0);}
    drop(clients);
    // Disconnect and relisten complete asynchronously after the last close.
    for _ in 0..100 {
        match File::open(&pipe) {
            Ok(_) => break,
            Err(e) if e.raw_os_error()==Some(231) => std::thread::sleep(std::time::Duration::from_millis(10)),
            Err(e) => panic!("reopen: {e}"),
        }
    }
    for _ in 0..64 {
        let mut f=OpenOptions::new().read(true).write(true).open(&pipe).unwrap();
        f.write_all(&[1; 16*1024]).unwrap();
        for _ in 0..2 { assert_eq!(f.read(&mut [0;16]).unwrap(),0); }
    }
    let handle=unsafe {CreateFileA(b"nUl\0".as_ptr(),0xc0000000,3,null,3,0,null)};
    assert_ne!(handle as isize,-1);
    let mut f=unsafe {File::from_raw_handle(handle)};
    private(&f);
    f.write_all(b"also ignored").unwrap();
    assert_eq!(f.read(&mut [0;8]).unwrap(),0);
    std::thread::scope(|s| {
        for _ in 0..4 {s.spawn(|| {
            for _ in 0..128 {
                let mut sink=File::create("NUL").unwrap();
                sink.write_all(&[9;4096]).unwrap();
                assert_eq!(File::open("NUL").unwrap().read(&mut [0;32]).unwrap(),0);
            }
        });}
    });
    for name in ["NULL", "NUL-file", "notNUL"] {
        fs::write(name,b"keep").unwrap();
        assert_eq!(fs::read(name).unwrap(),b"keep");
    }
    let restricted=std::env::temp_dir().join(".ordinary-container");
    assert_eq!(File::open(restricted).unwrap_err().kind(),std::io::ErrorKind::PermissionDenied);
    assert!(File::open(r"\\.\pipe\LOCAL\missing-NUL").is_err());
    assert!(File::create_new("NUL").is_err());
    let shell=std::env::var("COMSPEC").unwrap();
    let native=std::env::var("CHICKEN_WINDOWS_NUL").unwrap()=="native";
    let suffix=if native {r"\system32\cmd.exe"} else {r"\shell\cmd.exe"};
    assert!(shell.to_ascii_lowercase().ends_with(suffix), "{shell}");
    assert_eq!(std::env::current_exe().unwrap().with_file_name("cmd.exe").is_file(),!native);
    if native {assert!(fs::read_to_string("check.cmd").unwrap().contains(">>\"NUL\""));}
    for program in [&shell[..],"cmd"] {
        let out=std::process::Command::new(program).args(["/d","/c","echo discarded >NUL 2>&1"]).output().unwrap();
        assert!(out.status.success() && out.stdout.is_empty() && out.stderr.is_empty(),"{program} {out:?}");
    }
    let batch=std::process::Command::new(&shell).args(["/d","/c","call check.cmd"]).output().unwrap();
    assert_eq!(batch.status.code(),Some(23),"{batch:?}");
    assert_eq!(batch.stdout,b"visible\r\n>NUL\r\n","{batch:?}");
    assert!(batch.stderr.is_empty(),"{batch:?}");
    assert!(fs::read("empty").unwrap().is_empty());
    assert!(fs::read("other").unwrap().is_empty());
    // Neither file was in the original snapshot. The sibling copy must
    // preserve %~dp0, arguments and the nested script's exit status.
    let dir=std::env::temp_dir().join("generated scripts");
    fs::create_dir(&dir).unwrap();
    let script=dir.join("outer.cmd");
    let child=dir.join("inner.bat");
    let source="@echo off\r\necho ignore >NUL || exit /b 31\r\ncall \"%~dp0inner.bat\" %1\r\nexit /b %errorlevel%\r\n";
    let inner="@echo off\r\ntype NUL >\"%~dp0empty.txt\" || exit /b 32\r\necho ignore 2>NUL >>nul <NUL\r\necho %1\r\nexit /b 29\r\n";
    fs::write(&script,source).unwrap();
    fs::write(&child,inner).unwrap();
    for arg in ["first","second"] {
        let out=std::process::Command::new(&shell).args(["/d","/c","call"]).arg(&script).arg(arg).output().unwrap();
        assert_eq!(out.status.code(),Some(29),"{out:?}");
        assert_eq!(out.stdout,format!("{arg}\r\n").as_bytes(),"{out:?}");
        assert!(out.stderr.is_empty(),"{out:?}");
        assert_eq!(fs::read_to_string(&script).unwrap(),source);
        assert_eq!(fs::read_to_string(&child).unwrap(),inner);
        assert!(fs::read(dir.join("empty.txt")).unwrap().is_empty());
        assert_eq!(fs::read_dir(&dir).unwrap().count(),3);
    }
    fs::write("generated.cmd","@echo off\r\necho discard >nul && echo generated\r\n").unwrap();
    let gen=std::process::Command::new("cmd").args(["/d","/c","generated.cmd"]).output().unwrap();
    assert!(gen.status.success() && gen.stdout==b"generated\r\n" && gen.stderr.is_empty(),"{gen:?}");
    let chain=std::process::Command::new(&shell).args(["/d","/c","echo discarded >NUL && echo visible"]).output().unwrap();
    assert!(chain.status.success() && chain.stdout==b"visible\r\n" && chain.stderr.is_empty(),"{chain:?}");
    let exit=std::process::Command::new(&shell).args(["/d","/c","exit /b 17 2>nul"]).status().unwrap();
    assert_eq!(exit.code(),Some(17));
    println!("cargo:rustc-env=NULL_TEST=ok");
}`)},
	}}
	data, err := b.Execute(context.Background(), 0, j, Services{Dependencies: http.NotFoundHandler()})
	if err != nil || !bytes.HasPrefix(data, []byte("MZ")) {
		t.Fatalf("dependency NUL: %d bytes, %v", len(data), err)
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

// The worker exists only inside the image. Never run compiler commands in
// the agent. Its stdout is a single binary artifact, stderr is diagnostic.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

func main() {
	// Linux nice values are per thread. Start the compiler on the same
	// thread that lowered its scheduling priority in checkSandbox.
	runtime.LockOSThread()
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if err := checkSandbox(); err != nil {
		return err
	}
	if runtime.GOOS == "darwin" && len(os.Args) == 2 && os.Args[1] == "probe" {
		_, err := fmt.Print("sandboxed")
		return err
	}
	if runtime.GOOS == "windows" && len(os.Args) == 2 && os.Args[1] == "--probe" {
		// Cargo and CMake open NUL for subprocesses. Some Windows Server
		// builds do not grant LPAC access to that kernel device.
		f, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
		if os.IsPermission(err) {
			_, err = fmt.Print("strict-no-nul")
			return err
		}
		if err != nil {
			return err
		}
		f.Close()
		_, err = fmt.Print("strict")
		return err
	}
	j, err := job.ReadWorkerInput(os.Stdin)
	if err != nil {
		return err
	}
	project := len(os.Args) == 4
	if runtime.GOOS == "darwin" {
		project = len(os.Args) == 2 && os.Args[1] == "project"
	}
	if runtime.GOOS == "windows" {
		project = os.Getenv("CHICKEN_PIPE") != ""
	}
	if j.IsProject() != project {
		return fmt.Errorf("incorrect worker mode")
	}
	if err = j.Validate(true); err != nil {
		return err
	}
	if j.IsProject() {
		return runProject(j)
	}
	dir, err := os.MkdirTemp(scratchDir(), "build-")
	if err != nil {
		return err
	}
	if err = os.Chdir(dir); err != nil {
		return err
	}
	for _, f := range j.Files {
		if err = os.MkdirAll(filepath.Dir(f.Name), 0700); err != nil {
			return err
		}
		if err = os.WriteFile(f.Name, f.Data, 0600); err != nil {
			return err
		}
	}
	if j.Kind == job.Entry {
		// A library preserves Rust metadata and lets the local rustc choose the
		// correct startup objects and standard libraries for the final executable.
		j.Input.Data = append(j.Input.Data, []byte("\npub fn __chicken_main() -> impl std::process::Termination { main() }\n")...)
	}
	if j.Kind == job.RustStart {
		j.Input = job.File{Name: "start.rs", Data: []byte("fn main() -> impl std::process::Termination { chicken_entry::__chicken_main() }")}
	}
	if j.Streamed() {
		f, err := os.OpenFile(j.Input.Name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		err = j.CopySource(f)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	} else if j.Input.Name != "" {
		if err = os.MkdirAll(filepath.Dir(j.Input.Name), 0700); err != nil {
			return err
		}
		if err = os.WriteFile(j.Input.Name, j.Input.Data, 0600); err != nil {
			return err
		}
	}
	args := command(j)
	if args[0] == "/usr/bin/rustc" && os.Getenv("CHICKEN_RUST_TARGET") == "disabled" {
		return fmt.Errorf("Rust is unavailable for this platform")
	}
	out := "artifact"
	if runtime.GOOS == "darwin" {
		args[0] = macTool(filepath.Base(args[0]))
		if j.Kind == job.RustStart || j.Kind == job.RustLink {
			args = append(args, "-Clinker="+macTool("clang"))
		}
	}
	if runtime.GOOS == "windows" {
		args[0] = windowsTool(filepath.Base(args[0]))
		if j.Kind == job.Link || j.Kind == job.RustStart || j.Kind == job.RustLink {
			out += ".exe"
			args[len(args)-1] = out
		}
		if j.Kind == job.Link {
			args = append(args, "-static", "-no-canonical-prefixes", "--ld-path="+windowsTool("ld.lld"))
		}
		if j.Kind == job.RustStart || j.Kind == job.RustLink {
			args = append(args, "-Clinker="+windowsTool("chicken-rust-link"), "-Clink-self-contained=yes")
		}
	}
	cmd := exec.Command(args[0], args[1:]...)
	// stdin already reached EOF while reading the job. Do not ask the Go
	// runtime to open the system NUL device inside an LPAC.
	cmd.Stdin = os.Stdin
	cmd.Stderr = os.Stderr
	cmd.Stdout = os.Stderr
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/tmp", "TMPDIR=/tmp", "LANG=C.UTF-8"}
	if runtime.GOOS == "windows" {
		cmd.Env = windowsEnv()
	} else if runtime.GOOS == "darwin" {
		cmd.Env = os.Environ()
	}
	if err = cmd.Run(); err != nil {
		return err
	}
	f, err := os.Open(out)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := job.Read(f, j.OutputLimit())
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(b)
	return err
}

func command(j job.Job) []string {
	var args []string
	switch j.Kind {
	case job.PreC, job.PreCPP:
		driver := "/usr/local/bin/clang"
		if j.Kind == job.PreCPP {
			driver += "++"
		}
		args = []string{driver}
		if runtime.GOOS == "darwin" {
			// Match the fixed settings of the signed Cargo helper. No
			// local overlay or driver configuration comes from the client.
			args = append(args, "--no-default-config", "-fno-crash-diagnostics", "-fno-modules", "-fintegrated-as")
		}
		args = append(args, j.Flags...)
		args = append(args, "-c", j.Input.Name)
	case job.CargoLib:
		args = []string{"/usr/bin/rustc", "--edition=" + j.Edition, "--crate-type=rlib", "--crate-name", j.CrateName}
		args = append(args, j.Flags...)
		args = append(args, j.Input.Name)
	case job.C, job.CPP:
		args = []string{"/usr/local/bin/clang", "-std=c17"}
		if j.Kind == job.CPP {
			args = []string{"/usr/local/bin/clang++", "-std=c++20"}
		}
		args = append(args, "-c", j.Input.Name)
	case job.Link:
		args = []string{"/usr/local/bin/clang++"}
		for _, f := range j.Files {
			args = append(args, f.Name)
		}
	case job.Entry, job.Lib:
		name := job.Crate(j.Input.Name)
		if j.Kind == job.Entry {
			name = "chicken_entry"
		}
		args = []string{"/usr/bin/rustc", "--edition=2021", "--crate-type=rlib", "--crate-name", name, j.Input.Name}
	case job.RustLink, job.RustStart:
		args = []string{"/usr/bin/rustc", "--edition=2021", "--crate-type=bin", j.Input.Name}
		for _, f := range j.Files {
			name := strings.TrimSuffix(strings.TrimPrefix(f.Name, "lib"), filepath.Ext(f.Name))
			args = append(args, "--extern", name+"="+f.Name)
		}
	}
	if len(args) > 0 && args[0] == "/usr/bin/rustc" {
		if target := os.Getenv("CHICKEN_RUST_TARGET"); target != "" {
			args = append(args, "--target", target, "-Clinker="+rustLinker(target))
		}
	}
	return append(args, "-o", "artifact")
}

func rustLinker(target string) string {
	if strings.HasPrefix(target, "wasm32-") {
		return "/usr/bin/wasm-ld"
	}
	return "/usr/local/bin/clang"
}

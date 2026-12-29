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
	data, err := job.Read(os.Stdin, 46<<20)
	if err != nil {
		return err
	}
	var j job.Job
	if err = job.Decode(data, &j); err != nil {
		return err
	}
	if j.IsProject() != (len(os.Args) == 4) {
		return fmt.Errorf("incorrect worker mode")
	}
	if err = j.Validate(true); err != nil {
		return err
	}
	if j.IsProject() {
		return runProject(j)
	}
	dir, err := os.MkdirTemp("/tmp", "build-")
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
	if j.Input.Name != "" {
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
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stderr = os.Stderr
	cmd.Stdout = os.Stderr
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/tmp", "TMPDIR=/tmp", "LANG=C.UTF-8"}
	if err = cmd.Run(); err != nil {
		return err
	}
	f, err := os.Open("artifact")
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
		args = append([]string{driver}, j.Flags...)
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

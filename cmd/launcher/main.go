// The launcher is installed inside the compiler image. Cargo and Ninja invoke
// it only within the initiator's project sandbox. It has no TLS credentials.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/relay"
)

func main() {
	if filepath.Base(os.Args[0]) == "chicken-rust-link.exe" {
		bin := filepath.Join(os.Getenv("CHICKEN_SDK"), "bin")
		lib := filepath.Join(os.Getenv("CHICKEN_SDK"), "lib", "rustlib", "x86_64-pc-windows-gnu", "lib", "self-contained")
		args := []string{"-no-canonical-prefixes", "--ld-path=" + filepath.Join(bin, "ld.lld.exe"), "-L" + lib}
		// Rust std in build.rs (including cc-rs) creates child streams too.
		// Resolve its stdio import before rustc's system libraries. Never
		// introduce an SDK DLL dependency in the application being built.
		if strings.HasPrefix(os.Getenv("CARGO_CRATE_NAME"), "build_script_") &&
			os.Getenv("CARGO_BIN_NAME") == "" && !slices.Contains(os.Args, "-shared") {
			args = append(args, filepath.Join(bin, "build-script.a"))
			if err := buildScriptShell(os.Getenv("CHICKEN_SCRATCH"), os.Args[1:]); err != nil {
				fmt.Fprintln(os.Stderr, "Cargo project shell:", err)
				os.Exit(1)
			}
		}
		args = append(args, os.Args[1:]...)
		if err := local(filepath.Join(bin, "clang.exe"), args); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "missing compiler")
		os.Exit(1)
	}
	compiler, args := os.Args[1], os.Args[2:]
	if cc, ok := cargoCompiler(os.Args[0]); ok {
		compiler, args = cc, os.Args[1:]
	}
	var done bool
	var err error
	switch name := strings.TrimSuffix(filepath.Base(compiler), ".exe"); {
	case compiler == "--download":
		done, err = true, download(args)
	case name == "rustc":
		done, err = rust(compiler, args)
	case name == "clang" || strings.HasPrefix(name, "clang-"):
		done, err = clang(compiler, args, false)
	case name == "clang++" || strings.HasPrefix(name, "clang++-"):
		done, err = clang(compiler, args, true)
	}
	if err == nil && !done {
		err = local(compiler, args)
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "chicken launcher:", err)
		os.Exit(1)
	}
}

// Rust searches the build script's own directory before System32 and
// the parent PATH. Place the project shell only in the pinned Cargo
// layout for host build scripts. os.Link never replaces an existing file.
func buildScriptShell(scratch string, args []string) error {
	if os.Getenv("CHICKEN_WINDOWS_NUL") == "native" {
		return nil
	}
	path := buildScriptShellPath(scratch, args)
	if path == "" {
		return nil
	}
	return os.Link(filepath.Join(scratch, "project-shell.exe"), path)
}

func buildScriptShellPath(scratch string, args []string) string {
	i := slices.Index(args, "-o")
	if i < 0 || i+1 >= len(args) || !filepath.IsAbs(scratch) {
		return ""
	}
	root := filepath.Join(scratch, "out")
	rel, err := filepath.Rel(root, args[i+1])
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) != 6 || (parts[0] != "debug" && parts[0] != "release") || parts[1] != "build" ||
		parts[4] != "out" || !strings.HasPrefix(parts[5], "build_script_") || !strings.HasSuffix(parts[5], ".exe") {
		return ""
	}
	return filepath.Join(root, filepath.Dir(rel), "cmd.exe")
}

func local(compiler string, args []string) error {
	cmd := exec.Command(compiler, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func dispatch(j job.Job, out string) (bool, error) {
	data, err := relay.Compile(context.Background(), j)
	if err != nil || data == nil {
		return false, err
	}
	return true, os.WriteFile(out, data, 0600)
}

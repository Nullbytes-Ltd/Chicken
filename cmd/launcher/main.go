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
	"strings"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/relay"
)

func main() {
	if filepath.Base(os.Args[0]) == "chicken-rust-link.exe" {
		bin := filepath.Join(os.Getenv("CHICKEN_SDK"), "bin")
		lib := filepath.Join(os.Getenv("CHICKEN_SDK"), "lib", "rustlib", "x86_64-pc-windows-gnu", "lib", "self-contained")
		args := append([]string{"-no-canonical-prefixes", "--ld-path=" + filepath.Join(bin, "ld.lld.exe"), "-L" + lib}, os.Args[1:]...)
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

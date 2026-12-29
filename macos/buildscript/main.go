// The signed project service installs this executable as Cargo's rustc
// wrapper. Cargo invokes the same executable with no arguments to interpret
// build scripts. Generated project code is never a native executable here.
package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const wasiTarget = "wasm32-wasip1"

func main() {
	if err := run(os.Args[1:]); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() > 0 {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "Chicken Cargo build script:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return interpret(context.Background())
	}
	compiler, flags := args[0], args[1:]
	if compiler != os.Getenv("RUSTC") || !filepath.IsAbs(compiler) {
		return errors.New("expected the packaged Rust compiler")
	}
	// The project worker always requests an explicit native target. Cargo
	// leaves --target off host tools and their build dependencies.
	host, err := hostUnit(flags)
	if err != nil {
		return err
	}
	if host {
		if value(flags, "--crate-type") == "bin" {
			return compileScript(compiler, flags)
		}
		if isRegistryCC(flags) {
			return compileCCAdapter(compiler, flags)
		}
		return invoke(compiler, wasmFlags(flags))
	}
	if os.Getenv("CHICKEN_DISTRIBUTE") == "1" && value(flags, "--target") != "" {
		return invoke(os.Getenv("CHICKEN_LAUNCHER"), args)
	}
	return invoke(compiler, flags)
}

func invoke(bin string, args []string) error {
	cmd := exec.Command(bin, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func value(args []string, opt string) string {
	for i, arg := range args {
		if arg == opt && i+1 < len(args) {
			return args[i+1]
		}
		if v, ok := strings.CutPrefix(arg, opt+"="); ok {
			return v
		}
	}
	return ""
}

var scriptName = regexp.MustCompile("^build_script_[A-Za-z0-9_]+$")
var extraName = regexp.MustCompile("^-[a-f0-9]{1,32}$")

func hostUnit(args []string) (bool, error) {
	if value(args, "--out-dir") == "" || value(args, "--target") != "" {
		return false, nil
	}
	switch value(args, "--crate-type") {
	case "bin":
		if !scriptName.MatchString(value(args, "--crate-name")) {
			return false, errors.New("unsupported Cargo host binary")
		}
		return true, nil
	case "lib", "rlib":
		return true, nil
	case "proc-macro":
		return false, errors.New("native procedural macros are not supported in macOS project builds")
	default:
		return false, errors.New("unsupported Cargo host artifact")
	}
}

// Keep rustc's dependency tracking, edition, features and diagnostics.
// Cargo's Apple-specific split debug setting doesn't apply to WASI.
func wasmFlags(args []string) []string {
	out := []string{"--target", wasiTarget}
	for i := 0; i < len(args); i++ {
		if args[i] == "-C" && i+1 < len(args) && strings.HasPrefix(args[i+1], "split-debuginfo=") {
			i++
			continue
		}
		out = append(out, args[i])
	}
	return append(out, "-Cdebuginfo=0")
}

// Cargo uses different executable aliases across releases. Key the module
// by the package directory Cargo supplies during both compilation and run.
// The directory is private to this one build and never reused by the host.
func moduleName() string {
	return fmt.Sprintf("scripts/%x.wasm", sha256.Sum256([]byte(os.Getenv("CARGO_MANIFEST_DIR"))))
}

func relative(base, path string) (string, error) {
	rel, err := filepath.Rel(base, path)
	if !filepath.IsAbs(base) || !filepath.IsAbs(path) || err != nil || !filepath.IsLocal(rel) || rel == "." {
		return "", errors.New("path outside project sandbox")
	}
	return rel, nil
}

func compileScript(compiler string, args []string) error {
	scratch := os.Getenv("CHICKEN_SCRATCH")
	out := value(args, "--out-dir")
	if _, err := relative(scratch, os.Getenv("CARGO_MANIFEST_DIR")); err != nil {
		return err
	}
	target := filepath.Join(scratch, "out")
	rel, err := relative(target, out)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(target)
	if err != nil {
		return err
	}
	defer root.Close()
	dir, err := root.OpenRoot(rel)
	if err != nil {
		return err
	}
	defer dir.Close()

	var suffix string
	for _, arg := range args {
		if v, ok := strings.CutPrefix(strings.TrimPrefix(arg, "-C"), "extra-filename="); ok {
			if !extraName.MatchString(v) {
				return errors.New("invalid Cargo output suffix")
			}
			suffix = v
		}
	}
	name := value(args, "--crate-name") + suffix
	emit := slices.Index(args, "--emit=dep-info,link")
	if emit < 0 || slices.Contains(args, "-o") {
		return errors.New("unsupported Cargo build-script output options")
	}
	if err := os.MkdirAll(filepath.Join(scratch, "scripts"), 0700); err != nil {
		return err
	}
	module := filepath.Join(scratch, moduleName())
	if _, err := os.Lstat(module); !os.IsNotExist(err) {
		return errors.New("duplicate build-script unit for package")
	}
	flags := slices.Clone(args)
	flags[emit] = "--emit=dep-info,link=" + module
	if err := invoke(compiler, wasmFlags(flags)); err != nil {
		return err
	}

	// Cargo expects a runnable path next to the dep-info file. Only the
	// pre-installed signed interpreter is executable, never the wasm module.
	runner, err := os.Executable()
	if err != nil {
		return err
	}
	return dir.Symlink(runner, name)
}

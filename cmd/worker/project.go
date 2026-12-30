package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/winbatch"
)

var sourceRoot = "/build/src"
var buildRoot = "/build/out"
var launcherPath = "/usr/local/bin/launcher"
var providerPath = "/etc/chicken/provider.cmake"

func scratchDir() string {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return os.TempDir()
	}
	return "/tmp"
}

func macTool(name string) string {
	switch name {
	case "clang":
		return os.Getenv("CC")
	case "clang++":
		return os.Getenv("CXX")
	default:
		return os.Getenv(strings.ToUpper(name))
	}
}

func windowsTool(name string) string {
	if name == "cargo" {
		name = "chicken-cargo"
	}
	return filepath.Join(os.Getenv("CHICKEN_SDK"), "bin", name+".exe")
}

// Keep a single copy in the job, on the same volume as Cargo's private
// build directories. Never create a hard link to the read-only SDK.
func stageProjectShell() error {
	src, err := os.Open(filepath.Join(os.Getenv("CHICKEN_SDK"), "shell", "cmd.exe"))
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(filepath.Join(scratchDir(), "project-shell.exe"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	closeErr := dst.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// Probe child creation in the same disposable LPAC and Job Object as
// the isolation checks. Never grant a project relay for these fixed inputs.
func probeWindowsProjects() error {
	probe := "strict-v3 " + os.Getenv("CHICKEN_WINDOWS_NUL")
	// Exercise the actual command processor and stream inside the probe's
	// disposable container. Withhold both project kinds on incompatibility.
	if !winbatch.ValidPipe(os.Getenv("CHICKEN_NUL")) {
		_, err := fmt.Print(probe)
		return err
	}
	if os.Getenv("CHICKEN_WINDOWS_NUL") != "native" {
		shell := exec.Command(filepath.Join(os.Getenv("CHICKEN_SDK"), "shell", "cmd.exe"),
			"/d", "/c", "type NUL >NUL && echo ready")
		shell.Stdin = os.Stdin
		if out, err := shell.Output(); err != nil || strings.TrimSpace(string(out)) != "ready" {
			_, err = fmt.Print(probe)
			return err
		}
	}
	files := map[string]string{
		"Cargo.toml":  "[package]\nname=\"probe\"\nversion=\"0.0.0\"\nedition=\"2021\"\n[lib]\npath=\"lib.rs\"\n",
		"lib.rs":      "",
		"build.ninja": "rule check\n  command = " + filepath.ToSlash(windowsTool("cmake")) + " -E true\nbuild check: check\n",
	}
	for path, data := range files {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			return err
		}
	}
	if tool("cargo", "fetch", "--offline").Run() == nil {
		probe += " cargo"
	}
	if tool("ninja", "-j1", "check").Run() == nil {
		probe += " cmake"
	}
	_, err := fmt.Print(probe)
	return err
}

// The Windows broker constructs an allowlisted environment from scratch.
func windowsEnv() []string {
	return append(os.Environ(), "CARGO_HOME="+filepath.Join(scratchDir(), "cargo"), "CARGO_NET_OFFLINE=true",
		"CARGO_TARGET_X86_64_PC_WINDOWS_GNU_LINKER="+windowsTool("chicken-rust-link"),
		"CARGO_TARGET_X86_64_PC_WINDOWS_GNU_RUSTFLAGS=-Clink-self-contained=yes",
		"CARGO_INCREMENTAL=0", "CC="+filepath.ToSlash(windowsTool("clang")), "CXX="+filepath.ToSlash(windowsTool("clang++")),
		"RUSTC="+windowsTool("rustc"), "CHICKEN_LAUNCHER="+launcherPath, "CHICKEN_SCRATCH="+filepath.ToSlash(scratchDir()),
		"CHICKEN_PREPARE_BATCH="+filepath.Join(os.Getenv("CHICKEN_SDK"), "shell", "chicken-prepare-batch.exe"))
}

func runProject(j job.Job) error {
	nativeNUL := runtime.GOOS == "windows" && os.Getenv("CHICKEN_WINDOWS_NUL") == "native"
	if j.Project.RequireNativeNUL && !nativeNUL {
		return errors.New("native Windows NUL unavailable in the current project sandbox")
	}
	if runtime.GOOS == "darwin" {
		sourceRoot = filepath.Join(scratchDir(), "src")
		buildRoot = filepath.Join(scratchDir(), "out")
		launcherPath = os.Getenv("CHICKEN_LAUNCHER")
		providerPath = os.Getenv("CHICKEN_PROVIDER")
	}
	if runtime.GOOS == "windows" {
		sourceRoot = filepath.Join(scratchDir(), "src")
		buildRoot = filepath.Join(scratchDir(), "out")
		launcherPath = filepath.ToSlash(windowsTool("launcher"))
		providerPath = filepath.ToSlash(filepath.Join(os.Getenv("CHICKEN_SDK"), "provider.cmake"))
		if j.Kind == job.Cargo && !nativeNUL {
			if err := stageProjectShell(); err != nil {
				return fmt.Errorf("stage Cargo project shell: %w", err)
			}
		}
	}
	if err := os.Mkdir(sourceRoot, 0700); err != nil {
		return err
	}
	if err := os.Chdir(sourceRoot); err != nil {
		return err
	}
	spare := job.MaxProject - j.Size()
	for _, f := range j.Files {
		if err := os.MkdirAll(filepath.Dir(f.Name), 0700); err != nil {
			return err
		}
		mode := os.FileMode(0600)
		if f.Executable {
			mode = 0700
		}
		if runtime.GOOS == "windows" && !nativeNUL {
			switch strings.ToLower(filepath.Ext(f.Name)) {
			case ".bat", ".cmd":
				body, err := winbatch.Rewrite(string(f.Data), os.Getenv("CHICKEN_NUL"), os.Getenv("CHICKEN_SDK"), spare)
				if err != nil {
					return fmt.Errorf("stage %s: %w", f.Name, err)
				}
				spare -= len(body) - len(f.Data)
				f.Data = []byte(body)
			}
		}
		if err := os.WriteFile(f.Name, f.Data, mode); err != nil {
			return err
		}
	}
	var output string
	var err error
	if j.Kind == job.Cargo {
		output, err = cargo(*j.Project)
	} else {
		output, err = cmake(*j.Project)
	}
	if err != nil {
		return err
	}
	// Resolve inside the workspace. LPAC has no rights to enumerate its
	// parents. Recheck the resolved path before opening the artifact.
	root := filepath.Dir(buildRoot)
	rel, err := filepath.Rel(root, output)
	if err != nil || !filepath.IsLocal(rel) {
		return errors.New("output outside build tree")
	}
	if err = os.Chdir(root); err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(rel)
	if err != nil {
		return err
	}
	if filepath.IsAbs(resolved) {
		resolved, err = filepath.Rel(root, resolved)
	}
	if err != nil || !filepath.IsLocal(resolved) {
		return errors.New("output outside build tree")
	}
	f, err := os.Open(resolved)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > job.MaxLink {
		return errors.New("invalid or oversized project output")
	}
	_, err = io.CopyN(os.Stdout, f, info.Size())
	return err
}

func tool(name string, args ...string) *exec.Cmd {
	if runtime.GOOS == "darwin" {
		cmd := exec.Command(macTool(name), args...)
		cmd.Env = os.Environ()
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		return cmd
	}
	if runtime.GOOS == "windows" {
		cmd := exec.Command(windowsTool(name), args...)
		cmd.Stdin = os.Stdin
		// Keep the system command processor and original scripts when
		// Windows grants the device to this specific job's LPAC token.
		tools := filepath.Join(os.Getenv("CHICKEN_SDK"), "tools")
		path := os.Getenv("PATH") + ";" + tools
		cmd.Env = windowsEnv()
		if os.Getenv("CHICKEN_WINDOWS_NUL") != "native" {
			shell := filepath.Join(os.Getenv("CHICKEN_SDK"), "shell")
			cmd.Env = append(cmd.Env, "ComSpec="+filepath.Join(shell, "cmd.exe"))
			path = shell + ";" + path
		}
		cmd.Env = append(cmd.Env, "PATH="+path)
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		return cmd
	}
	cmd := exec.Command("/usr/bin/"+name, args...)
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/tmp", "TMPDIR=/tmp", "LANG=C.UTF-8",
		"CARGO_HOME=/build/cargo", "CARGO_NET_OFFLINE=true", "CARGO_INCREMENTAL=0",
		"CC=/usr/local/bin/clang", "CXX=/usr/local/bin/clang++"}
	if target := os.Getenv("CHICKEN_RUST_TARGET"); target != "" {
		key := strings.ToUpper(strings.ReplaceAll(target, "-", "_"))
		cmd.Env = append(cmd.Env, "CHICKEN_RUST_TARGET="+target, "CARGO_TARGET_"+key+"_LINKER="+rustLinker(target),
			"HOST_CC=/usr/bin/clang", "HOST_CXX=/usr/bin/clang++")
	}
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	return cmd
}

type artifact struct {
	name, path   string
	binary, root bool
	dependency   bool
}

func selectArtifact(items []artifact, target string) (artifact, error) {
	var choices []artifact
	best := -1
	for _, a := range items {
		if target != "" && target != a.name {
			continue
		}
		rank := 0
		if a.binary {
			rank = 2
		} else if a.root {
			rank = 1
		}
		if a.dependency && target == "" {
			continue
		}
		if rank > best {
			choices = nil
			best = rank
		}
		if rank == best {
			choices = append(choices, a)
		}
	}
	if len(choices) == 0 {
		return artifact{}, fmt.Errorf("no matching executable or library for %q", target)
	}
	if len(choices) > 1 {
		var names []string
		for _, c := range choices {
			names = append(names, c.name)
		}
		sort.Strings(names)
		return artifact{}, fmt.Errorf("multiple outputs (%s), select a target or Cargo package", strings.Join(names, ", "))
	}
	return choices[0], nil
}

type cargoMessage struct {
	Reason   string
	Manifest string `json:"manifest_path"`
	Target   struct {
		Name string
		Kind []string
	}
	Executable string
	Filenames  []string
}

func cargo(o job.Options) (string, error) {
	target := os.Getenv("CHICKEN_RUST_TARGET")
	if runtime.GOOS == "darwin" {
		// A target equal to the host still separates Cargo's host-side
		// build dependencies from native application dependencies.
		target = os.Getenv("CHICKEN_APPLE_TARGET")
		if target == "" {
			return "", errors.New("missing native Rust target in signed macOS tools")
		}
	}
	if target == "disabled" {
		return "", errors.New("Rust is unavailable for this platform")
	}
	config, err := fetchCargo()
	if err != nil {
		return "", err
	}
	args := []string{"build", "--offline", "--message-format=json-render-diagnostics", "--target-dir", buildRoot, "--jobs", strconv.Itoa(o.Jobs)}
	args = append(args, config...)
	if target != "" {
		args = append(args, "--target", target)
	}
	if o.Release {
		args = append(args, "--release")
	}
	if o.Package != "" {
		args = append(args, "--package", o.Package)
	}
	if o.Library {
		args = append(args, "--lib")
	} else if o.Target != "" {
		args = append(args, "--bin", o.Target)
	}
	if o.Features != "" {
		args = append(args, "--features", o.Features)
	}
	cmd := tool("cargo", args...)
	if runtime.GOOS == "darwin" {
		wrapper := filepath.Join(filepath.Dir(launcherPath), "cargo-runner")
		cmd.Env = append(cmd.Env, "RUSTC_WRAPPER="+wrapper, "CHICKEN_RUST_TARGET="+target)
	} else if os.Getenv("CHICKEN_DISTRIBUTE") == "1" {
		// Give cc-rs single executable paths, including on Windows SDKs
		// installed under directories with spaces. Host tools for a cross
		// build keep HOST_CC/HOST_CXX and the native Rust linker.
		cc, cxx := "/usr/local/bin/chicken-clang", "/usr/local/bin/chicken-clang++"
		if runtime.GOOS == "windows" {
			cc, cxx = filepath.ToSlash(windowsTool("chicken-clang")), filepath.ToSlash(windowsTool("chicken-clang++"))
		}
		cmd.Env = append(cmd.Env, "RUSTC_WRAPPER="+launcherPath, "CC="+cc, "CXX="+cxx)
	}
	cmd.Stdout = nil
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err = cmd.Start(); err != nil {
		return "", err
	}
	var items []artifact
	scan := bufio.NewScanner(stdout)
	scan.Buffer(make([]byte, 4096), 2<<20)
	for scan.Scan() {
		var m cargoMessage
		if json.Unmarshal(scan.Bytes(), &m) != nil || m.Reason != "compiler-artifact" || len(m.Target.Kind) == 0 {
			continue
		}
		a := artifact{name: m.Target.Name, root: filepath.Clean(m.Manifest) == filepath.Join(sourceRoot, "Cargo.toml")}
		switch m.Target.Kind[0] {
		case "bin":
			if m.Executable != "" {
				a.binary = true
				a.path = m.Executable
				items = append(items, a)
			}
		case "lib", "rlib", "staticlib", "cdylib", "dylib":
			// Dependency artifacts in deps/ are not package outputs.
			for _, path := range m.Filenames {
				if filepath.Dir(filepath.Dir(path)) != filepath.Join(buildRoot, target) {
					continue
				}
				switch filepath.Ext(path) {
				case ".rlib", ".a", ".so", ".dylib", ".dll", ".lib", ".wasm":
					a.path = path
					items = append(items, a)
				}
			}
		}
	}
	if scan.Err() != nil {
		stdout.Close()
	}
	if err = cmd.Wait(); err != nil {
		return "", fmt.Errorf("cargo build: %w", err)
	}
	if err = scan.Err(); err != nil {
		return "", err
	}
	a, err := selectArtifact(items, o.Target)
	return a.path, err
}

func cmake(o job.Options) (string, error) {
	api := buildRoot + "/.cmake/api/v1"
	if err := os.MkdirAll(api+"/query", 0700); err != nil {
		return "", err
	}
	if err := os.WriteFile(api+"/query/codemodel-v2", nil, 0600); err != nil {
		return "", err
	}
	profile := "Debug"
	if o.Release {
		profile = "Release"
	}
	args := []string{"-S", sourceRoot, "-B", buildRoot, "-G", "Ninja", "-DCMAKE_BUILD_TYPE=" + profile, "-DCMAKE_PROJECT_TOP_LEVEL_INCLUDES=" + providerPath}
	if runtime.GOOS == "windows" {
		args = append(args, "-DCMAKE_C_COMPILER="+filepath.ToSlash(windowsTool("clang")), "-DCMAKE_CXX_COMPILER="+filepath.ToSlash(windowsTool("clang++")), "-DCMAKE_EXE_LINKER_FLAGS=-static -no-canonical-prefixes --ld-path="+filepath.ToSlash(windowsTool("ld.lld")))
		args = append(args, "-DCMAKE_MAKE_PROGRAM="+filepath.ToSlash(windowsTool("ninja")))
	}
	if runtime.GOOS == "darwin" {
		args = append(args, "-DCMAKE_OSX_SYSROOT="+os.Getenv("SDKROOT"), "-DCMAKE_MAKE_PROGRAM="+macTool("ninja"))
	}
	for _, def := range o.Defines {
		args = append(args, "-D"+def)
	}
	if system := os.Getenv("CHICKEN_SYSTEM"); system != "" {
		args = append(args, "-DCMAKE_SYSTEM_NAME="+system, "-DCMAKE_SYSTEM_PROCESSOR="+os.Getenv("CHICKEN_PROCESSOR"))
	}
	if toolchain := os.Getenv("CHICKEN_TOOLCHAIN"); toolchain != "" {
		args = append(args, "-DCMAKE_TOOLCHAIN_FILE="+toolchain)
	}
	if os.Getenv("CHICKEN_DISTRIBUTE") == "1" {
		args = append(args, "-DCMAKE_C_COMPILER_LAUNCHER="+launcherPath, "-DCMAKE_CXX_COMPILER_LAUNCHER="+launcherPath)
	}
	if err := tool("cmake", args...).Run(); err != nil {
		return "", fmt.Errorf("CMake configuration: %w", err)
	}
	items, err := cmakeArtifacts(api + "/reply")
	if err != nil {
		return "", err
	}
	a, err := selectArtifact(items, o.Target)
	if err != nil {
		return "", err
	}
	if err = tool("cmake", "--build", buildRoot, "--parallel", strconv.Itoa(o.Jobs), "--target", a.name).Run(); err != nil {
		return "", fmt.Errorf("CMake build: %w", err)
	}
	return a.path, nil
}

// Consult the CMake File API so OUTPUT_NAME, subdirectories, library targets
// and custom runtime output directories work without parsing CMake syntax.
func cmakeArtifacts(dir string) ([]artifact, error) {
	indexes, err := filepath.Glob(filepath.Join(dir, "index-*.json"))
	if err != nil || len(indexes) == 0 {
		return nil, errors.New("missing CMake File API index")
	}
	read := func(name string, v any) error {
		if name == "" || name != filepath.Base(name) {
			return errors.New("invalid CMake reply path")
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		return json.Unmarshal(b, v)
	}
	type ref struct{ JSONFile string }
	var index struct{ Reply map[string]ref }
	if err = read(filepath.Base(indexes[len(indexes)-1]), &index); err != nil {
		return nil, err
	}
	var model struct{ Configurations []struct{ Targets []ref } }
	if err = read(index.Reply["codemodel-v2"].JSONFile, &model); err != nil {
		return nil, err
	}
	var items []artifact
	for _, cfg := range model.Configurations {
		for _, ref := range cfg.Targets {
			var t struct {
				Name, Type string
				Paths      struct{ Source string }
				Artifacts  []struct{ Path string }
			}
			if err = read(ref.JSONFile, &t); err != nil {
				return nil, err
			}
			if len(t.Artifacts) == 0 {
				continue
			}
			switch t.Type {
			case "EXECUTABLE", "STATIC_LIBRARY", "SHARED_LIBRARY", "MODULE_LIBRARY":
			default:
				continue
			}
			path := t.Artifacts[0].Path
			if !filepath.IsAbs(path) {
				path = filepath.Join(buildRoot, path)
			}
			items = append(items, artifact{name: t.Name, path: path, binary: t.Type == "EXECUTABLE",
				dependency: strings.HasPrefix(filepath.ToSlash(t.Paths.Source), filepath.ToSlash(buildRoot)+"/_deps/")})
		}
	}
	return items, nil
}

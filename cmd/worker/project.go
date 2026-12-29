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
	"sort"
	"strconv"
	"strings"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

const sourceRoot = "/build/src"
const buildRoot = "/build/out"

func runProject(j job.Job) error {
	if err := os.Mkdir(sourceRoot, 0700); err != nil {
		return err
	}
	if err := os.Chdir(sourceRoot); err != nil {
		return err
	}
	for _, f := range j.Files {
		if err := os.MkdirAll(filepath.Dir(f.Name), 0700); err != nil {
			return err
		}
		mode := os.FileMode(0600)
		if f.Executable {
			mode = 0700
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
	resolved, err := filepath.EvalSymlinks(output)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(resolved, "/build/") {
		return errors.New("output outside build tree")
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > job.MaxLink {
		return errors.New("invalid or oversized project output")
	}
	f, err := os.Open(resolved)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.CopyN(os.Stdout, f, info.Size())
	return err
}

func tool(name string, args ...string) *exec.Cmd {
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
	if os.Getenv("CHICKEN_DISTRIBUTE") == "1" {
		cmd.Env = append(cmd.Env, "RUSTC_WRAPPER=/usr/local/bin/launcher")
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
		a := artifact{name: m.Target.Name, root: m.Manifest == sourceRoot+"/Cargo.toml"}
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
	args := []string{"-S", sourceRoot, "-B", buildRoot, "-G", "Ninja", "-DCMAKE_BUILD_TYPE=" + profile, "-DCMAKE_PROJECT_TOP_LEVEL_INCLUDES=/etc/chicken/provider.cmake"}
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
		args = append(args, "-DCMAKE_C_COMPILER_LAUNCHER=/usr/local/bin/launcher", "-DCMAKE_CXX_COMPILER_LAUNCHER=/usr/local/bin/launcher")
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
				dependency: strings.HasPrefix(t.Paths.Source, buildRoot+"/_deps/")})
		}
	}
	return items, nil
}

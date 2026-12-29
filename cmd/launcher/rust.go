package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

// Keep Cargo's dependency tracking and metadata pipeline in its original
// workspace. Offload code generation only for ordinary, self-contained
// libraries. Binaries, build scripts, proc macros and --extern stay local.
type rustPlan struct {
	name, edition, source, out, suffix string
	metadata, flags                    []string
}

var suffixPattern = regexp.MustCompile(`^-[0-9a-f]{1,32}$`)

func planRust(args []string) (rustPlan, bool) {
	p := rustPlan{edition: "2015", metadata: append([]string(nil), args...)}
	lib, emit := false, false
	var target string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--target", "--crate-name", "--crate-type", "--edition", "--out-dir", "--cfg", "--check-cfg", "--cap-lints", "-L", "-C":
			if i+1 == len(args) {
				return p, false
			}
			i++
			v := args[i]
			switch arg {
			case "--target":
				target = v
			case "--crate-name":
				p.name = v
			case "--crate-type":
				if lib || v != "lib" && v != "rlib" {
					return p, false
				}
				lib = true
			case "--edition":
				p.edition = v
			case "--out-dir":
				p.out = v
			case "--cfg":
				p.flags = append(p.flags, "--cfg="+v)
			case "--check-cfg", "--cap-lints": // Diagnostics are produced by local rustc.
			case "-L":
				if !strings.HasPrefix(v, "dependency=") {
					return p, false
				}
			case "-C":
				// Our Windows linker and startup flags apply only to final
				// links. The remote operation produces an rlib.
				if sdk := os.Getenv("CHICKEN_SDK"); sdk != "" && (v == "linker="+filepath.Join(sdk, "bin", "chicken-rust-link.exe") || v == "link-self-contained=yes") {
					continue
				}
				if os.Getenv("CHICKEN_RUST_TARGET") != "" && (v == "linker=/usr/local/bin/clang" || v == "linker=/usr/bin/wasm-ld") {
					continue
				}
				if strings.HasPrefix(v, "extra-filename=") {
					p.suffix = strings.TrimPrefix(v, "extra-filename=")
				} else {
					p.flags = append(p.flags, "-C"+v)
				}
			}
		default:
			switch {
			case strings.HasPrefix(arg, "--edition="):
				p.edition = strings.TrimPrefix(arg, "--edition=")
			case arg == "--emit=dep-info,metadata,link":
				emit = true
				p.metadata[i] = "--emit=dep-info,metadata"
			case arg == "--emit=dep-info,link":
				// Cargo sometimes omits a separate metadata output for a
				// top-level library. Still discover sources inside the project.
				emit = true
				p.metadata[i] = "--emit=dep-info"
			case strings.HasPrefix(arg, "--error-format="), strings.HasPrefix(arg, "--json="), strings.HasPrefix(arg, "--diagnostic-width="):
			case strings.HasSuffix(arg, ".rs") && job.SafePath(filepath.ToSlash(arg)) && p.source == "":
				p.source = filepath.ToSlash(arg)
			default:
				return p, false
			}
		}
	}
	// With --target, build scripts and their dependencies still run on the host.
	if target != os.Getenv("CHICKEN_RUST_TARGET") {
		return p, false
	}
	for _, f := range p.flags {
		if !job.RustOption(f) {
			return p, false
		}
	}
	return p, lib && emit && suffixPattern.MatchString(p.suffix) && p.name != "" && p.source != "" && p.out != "" && len(p.flags) <= 64
}

func (p rustPlan) unit(deps []byte) (job.Job, bool) {
	j := job.Job{Kind: job.CargoLib, CrateName: p.name, Edition: p.edition, Flags: p.flags}
	// Rustc emits Make-style dependency lines. Anything involving escaped
	// paths, absolute includes, generated data or environment reads stays local.
	line, _, _ := strings.Cut(string(deps), "\n")
	_, files, ok := strings.Cut(line, ": ")
	if !strings.Contains(files, "\\ ") {
		files = filepath.ToSlash(files)
	}
	if !ok || strings.Contains(files, "\\") || bytes.Contains(deps, []byte("# env-dep:")) {
		return j, false
	}
	left := job.MaxInput
	for _, path := range strings.Fields(files) {
		if !job.SafePath(path) || !strings.HasSuffix(path, ".rs") || len(j.Files) > job.MaxFiles {
			return j, false
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > int64(left) {
			return j, false
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return j, false
		}
		left -= len(b)
		f := job.File{Name: path, Data: b}
		if path == p.source {
			j.Input = f
		} else {
			j.Files = append(j.Files, f)
		}
	}
	return j, j.Validate(false) == nil
}

func rust(compiler string, args []string) (bool, error) {
	p, ok := planRust(args)
	if !ok {
		return false, nil
	}
	if err := local(compiler, p.metadata); err != nil {
		return false, err
	}
	stem := p.name + p.suffix
	dep, err := os.ReadFile(filepath.Join(p.out, stem+".d"))
	if err != nil {
		return false, nil
	}
	j, ok := p.unit(dep)
	if !ok {
		return false, nil
	}
	out := filepath.Join(p.out, "lib"+stem+".rlib")
	done, err := dispatch(j, out)
	if !done || err != nil {
		return done, err
	}
	// Match rustc's artifact notification for the completed link output.
	msg, err := json.Marshal(map[string]string{"$message_type": "artifact", "artifact": out, "emit": "link"})
	if err == nil {
		_, err = fmt.Fprintln(os.Stderr, string(msg))
	}
	return true, err
}

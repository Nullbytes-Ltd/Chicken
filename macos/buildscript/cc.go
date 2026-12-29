package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tetratelabs/wazero/api"
)

// Only adapt registry cc 1.x build dependencies. Leave ordinary target
// crates, application code, path dependencies and the cached crate intact.
func isRegistryCC(args []string) bool {
	if value(args, "--crate-name") != "cc" || os.Getenv("CARGO_PKG_NAME") != "cc" || os.Getenv("CARGO_PKG_VERSION_MAJOR") != "1" {
		return false
	}
	root := filepath.Join(os.Getenv("CHICKEN_SCRATCH"), "cargo", "registry", "src")
	rel, err := relative(root, os.Getenv("CARGO_MANIFEST_DIR"))
	if err != nil {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	return len(parts) == 2 && parts[1] == "cc-"+os.Getenv("CARGO_PKG_VERSION")
}

// Cargo starts build scripts through a symlink. Resolve that link to find
// sealed resources relative to the signed helper, never to the workspace.
func resource(name string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	if !strings.HasSuffix(exe, "/dev.nullbytes.Chicken.Project.xpc/Contents/MacOS/cargo-runner") {
		return "", errors.New("native compilation requires the signed Chicken project service")
	}
	return filepath.Join(filepath.Dir(filepath.Dir(exe)), "Resources", name), nil
}

func compileCCAdapter(compiler string, args []string) error {
	adapter, err := resource("cc.rs")
	if err != nil {
		return err
	}
	input := filepath.Join(os.Getenv("CARGO_MANIFEST_DIR"), "src", "lib.rs")
	flags := slices.Clone(args)
	for i, arg := range flags {
		if filepath.Ext(arg) != ".rs" {
			continue
		}
		path, err := filepath.Abs(arg)
		if err != nil || path != input {
			continue
		}
		flags[i] = adapter
		return invoke(compiler, wasmFlags(flags))
	}
	return errors.New("unsupported cc registry source layout")
}

type nativeTools struct{ Clang, ClangXX, Libtool, SDK string }

// Set at link time by package.py. An unpackaged helper cannot run tools.
var sealedTools string

func installedTools() (nativeTools, error) {
	var tools nativeTools
	data, err := base64.StdEncoding.DecodeString(sealedTools)
	if err != nil {
		return tools, err
	}
	if err = json.Unmarshal(data, &tools); err != nil {
		return tools, err
	}
	for _, p := range []string{tools.Clang, tools.ClangXX, tools.Libtool, tools.SDK} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return tools, errors.New("invalid signed native tool configuration")
		}
	}
	if filepath.Base(tools.Clang) != "clang" || tools.ClangXX != tools.Clang+"++" || filepath.Base(tools.Libtool) != "libtool" {
		return tools, errors.New("invalid signed Apple tools")
	}
	return tools, nil
}

const (
	maxRequest  = 32 << 10
	maxCompiles = 64
	maxArchives = 16
)

type nativeBridge struct {
	scratch, manifest, out string
	src, dst               *os.Root
	calls, units           int
}

// Treat every WASM import as untrusted, even if a script skips cc.rs and
// calls the ABI directly. One call builds one static archive synchronously.
func (b *nativeBridge) archive(ctx context.Context, m api.Module, ptr, n, errPtr, capacity uint32) uint32 {
	if n > maxRequest || capacity != 4096 {
		return ^uint32(0)
	}
	mem := m.Memory()
	input, ok := mem.Read(ptr, n)
	if !ok {
		return ^uint32(0)
	}
	diagnostics, ok := mem.Read(errPtr, capacity)
	if !ok {
		return ^uint32(0)
	}
	request, err := b.decode(string(input))
	if err == nil {
		var tools nativeTools
		tools, err = installedTools()
		if err == nil {
			err = b.compile(ctx, tools, request)
		}
	}
	if err != nil {
		return uint32(copy(diagnostics, err.Error()))
	}
	return 0
}

type nativeRequest struct {
	name                   string
	cpp                    bool
	files, includes, flags []string
}

var (
	libraryName = regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9_.+-]{0,95}$")
	define      = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]{0,95}(=([A-Za-z0-9_+./-]{0,192}|\"[A-Za-z0-9_+ ./-]{0,192}\"))?$")
	std         = regexp.MustCompile("^-std=(c|gnu)(89|90|99|11|17|18|2x|23|[+][+](98|03|11|14|17|20|2a|23|2b))$")
	safeFlag    = regexp.MustCompile("^-(O[0123szg]|g[0123]?|Wall|Wextra|Werror|Wpedantic|Wno-unused-parameter|w|pedantic|pthread|f(no-)?(PIC|pic|exceptions|rtti|omit-frame-pointer|function-sections|data-sections|fast-math|strict-aliasing|signed-char|unsigned-char|visibility-inlines-hidden)|fvisibility=(hidden|default|protected))$")
)

// The protocol is a library name, language and tagged UTF-8 fields separated
// by NUL. No field is ever interpreted as a program or argument vector.
func (b *nativeBridge) decode(data string) (r nativeRequest, err error) {
	b.calls++
	if b.calls > maxArchives || len(data) > maxRequest || !utf8.ValidString(data) {
		return r, errors.New("native request limit or encoding error")
	}
	fields := strings.Split(data, "\x00")
	if len(fields) < 4 || len(fields) > 258 || len(fields)%2 != 0 || !libraryName.MatchString(fields[0]) || (fields[1] != "c" && fields[1] != "cpp") {
		return r, errors.New("invalid native library request")
	}
	r.name, r.cpp = fields[0], fields[1] == "cpp"
	for i := 2; i < len(fields); i += 2 {
		key, v := fields[i], fields[i+1]
		switch key {
		case "file", "include":
			path, err := b.inputPath(v)
			if err != nil {
				return r, err
			}
			if key == "include" {
				r.includes = append(r.includes, path)
				continue
			}
			ext := filepath.Ext(path)
			if ext != ".c" && !(r.cpp && slices.Contains([]string{".cc", ".cpp", ".cxx", ".C"}, ext)) {
				return r, errors.New("expected C source or a C++ source with cpp(true)")
			}
			r.files = append(r.files, path)
		case "define":
			if !define.MatchString(v) {
				return r, errors.New("unsupported C macro")
			}
			r.flags = append(r.flags, "-D"+v)
		case "flag", "optional":
			if !safeFlag.MatchString(v) && !std.MatchString(v) {
				if key == "optional" {
					continue
				}
				return r, fmt.Errorf("unsupported native compiler option %q", v)
			}
			r.flags = append(r.flags, v)
		default:
			return r, errors.New("unsupported native build option")
		}
	}
	if len(r.files) == 0 || len(r.files) > maxCompiles-b.units {
		return r, errors.New("missing sources or native compilation budget exceeded")
	}
	b.units += len(r.files)
	return r, nil
}

// Map package-relative or absolute paths onto private copies. Reject
// traversal before cleaning, including paths that happen to resolve inside.
func (b *nativeBridge) inputPath(path string) (string, error) {
	invalid := errors.New("native input must be inside the package or OUT_DIR")
	if path == "" || len(path) > 1024 || strings.ContainsAny(path, "\r\n\\\x00") || slices.Contains(strings.Split(path, "/"), "..") {
		return "", invalid
	}
	prefix := "package"
	if filepath.IsAbs(path) {
		switch {
		case path == b.out || strings.HasPrefix(path, b.out+"/"):
			prefix = "generated"
			path = strings.TrimPrefix(path, b.out)
		case path == b.manifest || strings.HasPrefix(path, b.manifest+"/"):
			path = strings.TrimPrefix(path, b.manifest)
		default:
			return "", invalid
		}
		path = strings.TrimPrefix(path, "/")
	}
	path = filepath.Clean(path)
	if !fs.ValidPath(filepath.ToSlash(path)) || !filepath.IsLocal(path) {
		return "", invalid
	}
	return filepath.Join(prefix, path), nil
}

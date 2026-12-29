package build

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

// Discover recognizes an explicit manifest, a directory or the working
// directory. A list of ordinary input files still uses the original planner.
func Discover(kind string, args []string) (string, string, error) {
	if kind == "build" {
		kind = ""
	}
	if len(args) > 1 {
		if kind != "" {
			return "", "", errors.New("expected a single project directory or manifest")
		}
		return "", "", nil
	}
	root := "."
	if len(args) == 1 {
		root = args[0]
	}
	info, err := os.Stat(root)
	if err != nil {
		return "", "", err
	}
	if !info.IsDir() {
		base := filepath.Base(root)
		found := ""
		for _, k := range []string{job.Cargo, job.CMake} {
			if base == job.Manifest(k) {
				found = k
			}
		}
		if found == "" && kind == "" {
			return "", "", nil
		}
		if found == "" || (kind != "" && kind != found) {
			return "", "", errors.New("expected a project directory or matching manifest")
		}
		root, kind = filepath.Dir(root), found
	}
	if kind == "" {
		for _, k := range []string{job.Cargo, job.CMake} {
			if _, err := os.Stat(filepath.Join(root, job.Manifest(k))); err == nil {
				if kind != "" {
					return "", "", errors.New("both manifests found, use chicken cargo or chicken cmake")
				}
				kind = k
			} else if !errors.Is(err, fs.ErrNotExist) {
				return "", "", err
			}
		}
		if kind == "" {
			return "", "", errors.New("no Cargo.toml or CMakeLists.txt found, specify a project directory or source files")
		}
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", "", err
	}
	abs, err = filepath.EvalSymlinks(abs)
	return kind, abs, err
}

func skipPath(name string, isDir bool) bool {
	base := filepath.Base(name)
	if strings.HasPrefix(base, ".") && name != ".cargo" && base != ".cargo-checksum.json" {
		return true
	}
	if strings.HasPrefix(name, ".cargo/") && name != ".cargo/config" && name != ".cargo/config.toml" {
		return true
	}
	if isDir {
		if strings.HasPrefix(base, "cmake-build-") {
			return true
		}
		if name == "build" || name == "target" {
			return true
		}
		switch base {
		case "CMakeFiles", "node_modules", "__pycache__":
			return true
		}
	}
	switch strings.ToLower(filepath.Ext(base)) {
	case ".key", ".pem", ".p12", ".pfx", ".crt", ".o", ".obj", ".a", ".so", ".rlib", ".rmeta", ".exe":
		return true
	}
	return base == "CMakeCache.txt" || base == "a.out"
}

// Snapshot copies regular files only. The runtime never mounts the checkout.
// Credentials explicitly passed to the CLI are excluded even under a new name.
func Snapshot(kind, root, out string, options job.Options, exclude ...string) (job.Job, error) {
	j := job.Job{Kind: kind, Project: &options}
	var secrets []fs.FileInfo
	for _, path := range exclude {
		if path == "" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			return j, err
		}
		secrets = append(secrets, info)
	}
	target, err := os.Lstat(out)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return j, err
	}
	if target != nil {
		if !target.Mode().IsRegular() {
			return j, errors.New("project output must be a regular file")
		}
		for _, s := range secrets {
			if os.SameFile(s, target) {
				return j, errors.New("output would replace a credential")
			}
		}
		// Only binaries and empty files may be replaced. In particular,
		// never destroy a manifest or source file via a mistaken -o.
		f, err := os.Open(out)
		if err != nil {
			return j, err
		}
		var magic [8]byte
		n, readErr := f.Read(magic[:])
		f.Close()
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return j, readErr
		}
		if n != 0 && !bytes.HasPrefix(magic[:], []byte("\x7fELF")) && string(magic[:]) != "!<arch>\n" &&
			string(magic[:]) != "\x00asm\x01\x00\x00\x00" && !bytes.HasPrefix(magic[:], []byte("MZ\x90\x00")) &&
			!bytes.HasPrefix(magic[:], []byte("\xcf\xfa\xed\xfe")) {
			return j, errors.New("refusing to overwrite a non-binary project output")
		}
	}
	remaining := job.MaxProject
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		if skipPath(name, d.IsDir()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported symlink or special file %q", name)
		}
		if target != nil && os.SameFile(target, info) {
			return nil
		}
		for _, s := range secrets {
			if os.SameFile(s, info) {
				return nil
			}
		}
		if len(j.Files) >= job.MaxProjectFiles || info.Size() > int64(remaining) {
			return fmt.Errorf("project exceeds %d files or %d MiB at %q", job.MaxProjectFiles, job.MaxProject>>20, name)
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		data, err := job.Read(f, remaining)
		f.Close()
		if err != nil {
			return err
		}
		remaining -= len(data)
		j.Files = append(j.Files, job.File{Name: name, Data: data, Executable: info.Mode()&0111 != 0})
		return nil
	})
	if err != nil {
		return j, err
	}
	return j, j.Validate(true)
}

func Project(ctx context.Context, j job.Job, out string, local Worker, log io.Writer) error {
	result := local.Run(ctx, j)
	fmt.Fprintf(log, "local  %s project  %d credits\n", j.Kind, result.Credits)
	if result.Error != "" {
		return fmt.Errorf("%s: %s", j.Kind, clean(result.Error))
	}
	if len(result.Data) == 0 || len(result.Data) > j.OutputLimit() {
		return errors.New("invalid project artifact")
	}
	return Save(ctx, out, result.Data)
}

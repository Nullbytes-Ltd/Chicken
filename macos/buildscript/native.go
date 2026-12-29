package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// All work stays under the enclosing project XPC service's group, deadline,
// CPU budget, file limits and network restrictions. No guest-supplied tool,
// environment, output location or generic subprocess capability exists.
func (b *nativeBridge) compile(ctx context.Context, t nativeTools, r nativeRequest) error {
	dir, err := os.MkdirTemp(b.scratch, "native-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	budget := copyBudget{files: 8192, bytes: 48 << 20}
	for name, root := range map[string]*os.Root{"package": b.src, "generated": b.dst} {
		if err := budget.snapshot(root, filepath.Join(dir, name)); err != nil {
			return fmt.Errorf("snapshot native inputs: %w", err)
		}
	}
	overlay, err := writeOverlay(dir, t)
	if err != nil {
		return err
	}
	compiler, language := t.Clang, "c"
	if r.cpp {
		compiler, language = t.ClangXX, "c++"
	}
	base := []string{"--no-default-config", "-fno-crash-diagnostics", "-fno-modules", "-fintegrated-as",
		"-isysroot", t.SDK, "-ivfsoverlay", overlay, "-x", language, "-c", "-fPIC", "-ffunction-sections", "-fdata-sections"}
	if opt := os.Getenv("OPT_LEVEL"); len(opt) == 1 && strings.Contains("0123sz", opt) {
		base = append(base, "-O"+opt)
	}
	for _, inc := range r.includes {
		path := filepath.Join(dir, inc)
		if st, err := os.Stat(path); err != nil || !st.IsDir() {
			return errors.New("missing native include directory")
		}
		base = append(base, "-I", path)
	}
	base = append(base, r.flags...)
	archive := filepath.Join(dir, "archive.a")
	pack := []string{"-static", "-o", archive}
	for i, src := range r.files {
		path := filepath.Join(dir, src)
		if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
			return errors.New("missing native source file")
		}
		obj := filepath.Join(dir, strconv.Itoa(i)+".o")
		if err := runTool(ctx, dir, compiler, append(base, "-o", obj, path)); err != nil {
			return err
		}
		pack = append(pack, obj)
	}
	if err := runTool(ctx, dir, t.Libtool, pack); err != nil {
		return err
	}
	return publish(b.dst, "lib"+r.name+".a", archive)
}

// The compiler sees only private regular files. In particular it cannot
// follow package symlinks, open a service socket or discover other builds
// through the include paths supplied by the script.
type copyBudget struct {
	files int
	bytes int64
}

func (b *copyBudget) snapshot(root *os.Root, dest string) error {
	return fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		b.files--
		if b.files < 0 {
			return errors.New("too many native inputs")
		}
		target := filepath.Join(dest, path)
		if d.IsDir() {
			return os.Mkdir(target, 0700)
		}
		if !d.Type().IsRegular() {
			return errors.New("native inputs must be regular files")
		}
		f, err := root.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() || st.Size() > b.bytes {
			return errors.New("invalid or oversized native input")
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		n, err := io.CopyN(out, f, st.Size())
		b.bytes -= n
		if e := out.Close(); err == nil {
			err = e
		}
		return err
	})
}

// Redirect-only prevents #include and header discovery from falling back
// to the ambient filesystem. Reject toolchains without overlay support.
func writeOverlay(dir string, t nativeTools) (string, error) {
	var roots []map[string]string
	for _, p := range []string{filepath.Join(dir, "package"), filepath.Join(dir, "generated"), filepath.Dir(filepath.Dir(t.Clang)), t.SDK} {
		roots = append(roots, map[string]string{"type": "directory-remap", "name": p, "external-contents": p})
	}
	data, err := json.Marshal(map[string]any{"version": 0, "redirecting-with": "redirect-only", "roots": roots})
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "vfs.json")
	return path, os.WriteFile(path, data, 0600)
}

type toolLog []byte

func (l *toolLog) Write(p []byte) (int, error) {
	*l = append(*l, p[:min(len(p), 3072-len(*l))]...)
	return len(p), nil
}

func runTool(ctx context.Context, dir, tool string, args []string) error {
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Dir = dir
	cmd.Env = []string{"LANG=C", "HOME=" + dir, "TMPDIR=" + dir, "PATH=" + filepath.Dir(tool) + ":/usr/bin:/bin"}
	cmd.WaitDelay = time.Second
	var log toolLog
	cmd.Stderr, cmd.Stdout = &log, &log
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s failed: %w: %s", filepath.Base(tool), err, log)
	}
	return nil
}

// Never use a guest path as an archiver output or overwrite a pre-existing
// file. Only a complete bounded archive is copied to the guest's OUT_DIR.
func publish(dst *os.Root, name, archive string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < 8 || st.Size() > 32<<20 {
		return errors.New("invalid native archive size")
	}
	var magic [8]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil || string(magic[:]) != "!<arch>\n" {
		return errors.New("invalid native archive")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	out, err := dst.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.CopyN(out, f, st.Size())
	if e := out.Close(); err == nil {
		err = e
	}
	if err != nil {
		_ = dst.Remove(name)
	}
	return err
}

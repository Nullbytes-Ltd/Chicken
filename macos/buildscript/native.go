package main

import (
	"context"
	"debug/macho"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/relay"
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
		"-isysroot", t.SDK, "-ivfsoverlay", overlay, "-x", language}
	flags := []string{"-fPIC", "-ffunction-sections", "-fdata-sections"}
	if opt := os.Getenv("OPT_LEVEL"); len(opt) == 1 && strings.Contains("0123sz", opt) {
		flags = append(flags, "-O"+opt)
	}
	for _, inc := range r.includes {
		path := filepath.Join(dir, inc)
		if st, err := os.Stat(path); err != nil || !st.IsDir() {
			return errors.New("missing native include directory")
		}
		base = append(base, "-I", path)
	}
	// Defines are expanded here. Paths, SDK options and the VFS overlay
	// are local inputs and must never become worker arguments.
	for _, flag := range r.flags {
		if strings.HasPrefix(flag, "-D") {
			base = append(base, flag)
		} else {
			flags = append(flags, flag)
		}
	}
	base = append(base, flags...)
	archive := filepath.Join(dir, "archive.a")
	objects := make([]string, len(r.files))
	sources := make([]string, len(r.files))
	for i, src := range r.files {
		path := filepath.Join(dir, src)
		if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
			return errors.New("missing native source file")
		}
		sources[i] = path
		objects[i] = filepath.Join(dir, strconv.Itoa(i)+".o")
	}
	plan := nativePlan{dir: dir, compiler: compiler, args: base[:len(base):len(base)], flags: flags, cpp: r.cpp}
	lanes := 1
	if os.Getenv("CHICKEN_DISTRIBUTE") == "1" {
		plan.dispatch = relay.Compile
		// Cargo receives the validated project lane count through --jobs.
		if n, err := strconv.Atoi(os.Getenv("NUM_JOBS")); err == nil && n > 1 {
			lanes = min(n, 4)
		}
	}
	if err := compileUnits(ctx, len(sources), lanes, func(ctx context.Context, i int) error {
		return plan.unit(ctx, sources[i], objects[i])
	}); err != nil {
		return err
	}
	pack := append([]string{"-static", "-o", archive}, objects...)
	if err := runTool(ctx, dir, t.Libtool, pack); err != nil {
		return err
	}
	return publish(b.dst, "lib"+r.name+".a", archive)
}

// compileUnits overlaps remote requests but always associates the returned
// object with its source index. Join all work before archiving or cleanup.
func compileUnits(ctx context.Context, count, lanes int, unit func(context.Context, int) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	var next atomic.Int32
	for range min(lanes, count) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				i := int(next.Add(1)) - 1
				if i >= count {
					return
				}
				if err := unit(ctx, i); err != nil {
					cancel(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	return context.Cause(ctx)
}

type nativePlan struct {
	dir, compiler string
	args, flags   []string
	cpp           bool
	dispatch      func(context.Context, job.Job) ([]byte, error)
	local         sync.Mutex
}

func (p *nativePlan) unit(ctx context.Context, src, obj string) error {
	// Keep local Clang processes serial within this Cargo job, even while
	// multiple workers compile earlier preprocessed units.
	if p.dispatch != nil {
		cmd := toolCommand(ctx, p.dir, p.compiler, append(p.args, "-E", "-fminimize-whitespace", "-o", "-", src))
		var log toolLog
		cmd.Stderr = &log
		p.local.Lock()
		j, ok, err := relay.Preprocess(ctx, cmd, p.cpp, p.flags)
		p.local.Unlock()
		if err != nil {
			return fmt.Errorf("preprocess %s: %w: %s", filepath.Base(src), err, log)
		}
		if ok {
			defer j.Close()
			data, err := p.dispatch(ctx, j.Job)
			if err != nil {
				return fmt.Errorf("compile %s: %w", filepath.Base(src), err)
			}
			if data != nil {
				if !nativeObject(data) {
					return errors.New("expected a native Mach-O object from worker")
				}
				return os.WriteFile(obj, data, 0600)
			}
		}
	}
	p.local.Lock()
	defer p.local.Unlock()
	return runTool(ctx, p.dir, p.compiler, append(p.args, "-c", "-o", obj, src))
}

// Only thin, native object files belong in the static archive. Keep
// executables, archives and objects for another architecture out of libtool.
func nativeObject(data []byte) bool {
	cpu := macho.CpuArm64
	if runtime.GOARCH == "amd64" {
		cpu = macho.CpuAmd64
	}
	u32 := binary.LittleEndian.Uint32
	return len(data) >= 32 && len(data) <= job.MaxObject && u32(data) == macho.Magic64 &&
		u32(data[4:]) == uint32(cpu) && u32(data[12:]) == uint32(macho.TypeObj) &&
		u32(data[16:]) > 0 && u32(data[16:]) <= u32(data[20:])/8 &&
		uint64(u32(data[20:])) <= uint64(len(data)-32)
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

func toolCommand(ctx context.Context, dir, tool string, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Dir = dir
	cmd.Env = []string{"LANG=C", "HOME=" + dir, "TMPDIR=" + dir, "PATH=" + filepath.Dir(tool) + ":/usr/bin:/bin"}
	cmd.WaitDelay = time.Second
	return cmd
}

func runTool(ctx context.Context, dir, tool string, args []string) error {
	cmd := toolCommand(ctx, dir, tool, args)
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

package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
	"github.com/Nullbytes-Ltd/Chicken/internal/remote"
	"github.com/Nullbytes-Ltd/Chicken/internal/winfilter"
	"golang.org/x/sys/windows"
)

func SupportedAccount() bool {
	elevated, err := tokenValue(windows.GetCurrentProcessToken(), windows.TokenElevation)
	return err == nil && elevated == 0 && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64")
}

func toolRoot() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "chicken", "toolchains"), nil
}

func Installed(ctx context.Context) ([]string, error) {
	dir, err := toolRoot()
	if err != nil {
		return nil, err
	}
	items, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, item := range items {
		if !item.IsDir() || !platformName.MatchString(item.Name()) {
			continue
		}
		if _, err = os.Stat(filepath.Join(dir, item.Name(), "bin", "worker.exe")); err == nil {
			names = append(names, item.Name())
		}
	}
	return names, ctx.Err()
}

type cachedFile struct {
	Size, Modified int64
	Digest         string
}

// Each SDK belongs to the host owner. Reuse hashes for unchanged files in
// the same installation. Times and paths never enter the cross-host ID.
func fingerprint(ctx context.Context, root string) (string, error) {
	path := filepath.Join(filepath.Dir(root), "."+filepath.Base(root)+"-hashes.json")
	var prior map[string]cachedFile
	if f, err := os.Open(path); err == nil {
		if json.NewDecoder(io.LimitReader(f, 16<<20)).Decode(&prior) != nil {
			prior = nil
		}
		f.Close()
	}
	next := make(map[string]cachedFile)
	h := sha256.New()
	fmt.Fprintln(h, "windows", runtime.GOARCH)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("toolchain symlink: %s", path)
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("non-file toolchain entry: %s", path)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(path, root)
		rec := prior[name]
		if rec.Size != info.Size() || rec.Modified != info.ModTime().UnixNano() || !imageID.MatchString(rec.Digest) {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			content := sha256.New()
			if _, err = io.Copy(content, f); err != nil {
				return err
			}
			rec = cachedFile{info.Size(), info.ModTime().UnixNano(), fmt.Sprintf("%x", content.Sum(nil))}
		}
		next[name] = rec
		fmt.Fprintf(h, "%q %s\n", name, rec.Digest)
		return nil
	})
	if err != nil {
		return "", err
	}
	if f, e := os.CreateTemp(filepath.Dir(root), ".catalog-"); e == nil {
		defer os.Remove(f.Name())
		e = json.NewEncoder(f).Encode(next)
		if f.Close() == nil && e == nil {
			_ = os.Rename(f.Name(), path)
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

type windowsBackend struct {
	root   string
	policy pool.Policy
	offer  job.Capabilities
}

func (b *windowsBackend) Capabilities() job.Capabilities {
	c := b.offer
	c.MaxPreprocessed = b.policy.PreprocessedLimit()
	return c
}

// ConfigureFilter is called only at startup from the host CLI. Initiators
// may have private streams. Only an agent with native access can advertise.
func (b *windowsBackend) ConfigureFilter(name string, agent bool) (string, error) {
	if b.policy.Mode != "strict" {
		return "", errors.New("NUL filters require Strict mode")
	}
	kind, f, err := winfilter.Open(b.root, name)
	if err != nil {
		return "", err
	}
	f.Close()
	if agent {
		candidate := b.offer
		if job.BinaryFilter(kind) {
			candidate.MaxFilter = b.policy.FilterLimit()
		}
		candidate.Operations = append(candidate.Operations, kind)
		if err := candidate.Check(candidate.Image, kind); err != nil {
			return "", err
		}
		b.offer = candidate
	}
	return kind, nil
}

func openNative(ctx context.Context, p pool.Policy, platform string) (Backend, error) {
	if !SupportedAccount() {
		return nil, errors.New("use a non-elevated 64-bit Windows account")
	}
	if !platformName.MatchString(platform) || !filepath.IsLocal(platform) {
		return nil, errors.New("invalid platform name")
	}
	base, err := toolRoot()
	if err != nil {
		return nil, err
	}
	root := filepath.Join(base, platform)
	if !filepath.IsAbs(root) || strings.Contains(root, ";") || strings.HasPrefix(root, `\\`) {
		return nil, errors.New("toolchain requires a local absolute path")
	}
	has := func(exe string) bool {
		f, e := os.Stat(filepath.Join(root, "bin", exe+".exe"))
		return e == nil && f.Mode().IsRegular()
	}
	if !has("worker") || !has("launcher") || !has("clang") || !has("clang++") || !has("ld.lld") {
		return nil, fmt.Errorf("install the Windows toolchain in %s (see docs/windows.md)", root)
	}
	id, err := fingerprint(ctx, root)
	if err != nil {
		return nil, err
	}
	b := &windowsBackend{root: root, policy: p, offer: strict("windows-lpac", id, "job-commit")}
	if err := b.probe(ctx); err != nil {
		return nil, err
	}
	return b, nil
}

func (b *windowsBackend) probe(ctx context.Context) error {
	probe, err := b.invoke(ctx, nil, 0, Services{}, "")
	if err != nil {
		return fmt.Errorf("Windows isolation probe: %w", err)
	}
	return b.applyProbe(string(probe))
}

func (b *windowsBackend) applyProbe(probe string) error {
	var cmake, cargo bool
	var nul string
	if strings.HasPrefix(probe, "strict-v3 ") {
		var rest string
		nul, rest, _ = strings.Cut(strings.TrimPrefix(probe, "strict-v3 "), " ")
		if (nul != "native" && nul != "private") || strings.HasSuffix(probe, " ") {
			return errors.New("invalid Windows NUL probe")
		}
		probe = "strict-v2"
		if rest != "" {
			probe += " " + rest
		}
	}
	switch probe {
	case "strict-v2 cargo cmake":
		cargo, cmake = true, true
	case "strict-v2 cargo":
		cargo = true
	case "strict-v2 cmake":
		cmake = true
	case "strict-v2", "strict", "strict-no-nul":
		// Compile-only or old SDK. Require new child-process probes for projects.
	default:
		return errors.New("invalid Windows isolation probe")
	}
	has := func(names ...string) bool {
		for _, name := range names {
			f, err := os.Stat(filepath.Join(b.root, "bin", name))
			if err != nil || !f.Mode().IsRegular() {
				return false
			}
		}
		return true
	}
	b.offer.WindowsNUL = nul
	b.offer.Operations = []string{job.C, job.CPP, job.PreC, job.PreCPP, job.Link}
	cmake = cmake && has("cmake.exe", "ninja.exe")
	rust := has("rustc.exe", "chicken-rust-link.exe")
	cargo = cargo && rust && has("chicken-cargo.exe", "chick-io.dll", "build-script.a", "chicken-clang.exe", "chicken-clang++.exe")
	if cmake {
		b.offer.Operations = append(b.offer.Operations, job.CMake)
	}
	if rust {
		b.offer.Operations = append(b.offer.Operations, job.Lib, job.Entry, job.RustStart, job.RustLink, job.CargoLib)
	}
	if cargo {
		b.offer.Operations = append(b.offer.Operations, job.Cargo)
	}
	if !cargo || !cmake {
		fmt.Fprintf(os.Stderr, "Chicken: Windows SDK project probes (cargo=%t, cmake=%t). Reinstall the current SDK for missing tools.\n", cargo, cmake)
	}
	return nil
}

func (b *windowsBackend) Execute(ctx context.Context, slot int, j job.Job, svc Services) ([]byte, error) {
	if err := j.Validate(true); err != nil {
		return nil, err
	}
	if err := b.offer.Check(b.offer.Image, j.Kind); err != nil {
		return nil, err
	}
	if j.IsProject() && j.Project.RequireNativeNUL {
		if err := b.offer.CheckNativeNUL(); err != nil {
			return nil, err
		}
	}
	data, err := workerInput(b.policy, j)
	if err != nil {
		return nil, err
	}
	if !j.IsProject() {
		svc = Services{}
	}
	filter := ""
	if _, _, ok := job.NULFilter(j.Kind); ok {
		filter = j.Kind
	}
	return b.invoke(ctx, data, j.OutputLimit(), svc, filter)
}

func (b *windowsBackend) invoke(ctx context.Context, data io.Reader, limit int, svc Services, filter string) ([]byte, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(b.policy.Seconds)*time.Second)
	defer cancel()
	h, err := newJob(b.policy, filter != "")
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(h)
	sid, name, err := identity()
	if err != nil {
		return nil, err
	}
	defer windows.FreeSid(sid)
	defer func() {
		if hr, _, _ := deleteProfile.Call(uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(name)))); hr != 0 {
			fmt.Fprintf(os.Stderr, "Chicken: could not delete disposable profile %s (%#x)\n", name, hr)
		}
	}()
	dir, err := scratch(sid, name)
	if err != nil {
		return nil, fmt.Errorf("private workspace: %w", err)
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			fmt.Fprintln(os.Stderr, "Chicken: workspace cleanup:", err)
		}
	}()
	if err = canary(dir); err != nil {
		return nil, err
	}
	win, err := windows.GetWindowsDirectory()
	if err != nil {
		return nil, err
	}
	root, unmap, err := sdkPath(b.root)
	if err != nil {
		return nil, err
	}
	defer unmap()
	bin := filepath.Join(root, "bin")
	env := []string{"SystemRoot=" + win, "WINDIR=" + win, "PATH=" + bin + ";" + filepath.Join(win, "System32"), "TEMP=" + dir, "TMP=" + dir, "HOME=" + dir, "USERPROFILE=" + dir, "CHICKEN_SDK=" + root}
	env = append(env, "LOCALAPPDATA="+dir, "APPDATA="+dir, "ComSpec="+filepath.Join(win, "System32", "cmd.exe"))
	var args []string
	if limit == 0 {
		args = []string{"--probe"}
		limit = 64
	}
	if filter != "" {
		args = []string{"--nul-filter", filter}
	}
	if svc.Relay != nil || svc.Dependencies != nil || len(svc.Filters) != 0 {
		pipe := `\\.\pipe\` + name
		user, err := windows.GetCurrentProcessToken().GetTokenUser()
		if err != nil {
			return nil, err
		}
		acl := "D:P(A;;GA;;;" + user.User.Sid.String() + ")(A;;GRGW;;;" + sid.String() + ")S:(ML;;NW;;;LW)"
		l, err := winio.ListenPipe(pipe, &winio.PipeConfig{SecurityDescriptor: acl})
		if err != nil {
			return nil, fmt.Errorf("project pipe: %w", err)
		}
		defer remote.ServeRelay(ctx, l, 17, svc.Relay, svc.Dependencies, svc.Filters)()
		env = append(env, "CHICKEN_PIPE="+pipe)
		if len(svc.Filters) != 0 {
			var kinds []string
			for kind := range svc.Filters {
				kinds = append(kinds, kind)
			}
			env = append(env, "CHICKEN_NUL_FILTERS="+strings.Join(kinds, ","), fmt.Sprintf("CHICKEN_FILTER_LIMIT=%d", b.policy.FilterLimit()))
		}
		if svc.Relay != nil {
			env = append(env, "CHICKEN_DISTRIBUTE=1")
		}
	}
	return runProcess(ctx, h, sid, filepath.Join(bin, "worker.exe"), dir, args, env, data, limit)
}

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

// Match the contents of the entire owner-installed SDK, including headers,
// runtimes and helpers. An executable version string alone is not sufficient.
func fingerprint(ctx context.Context, root string) (string, error) {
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
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		content := sha256.New()
		if _, err = io.Copy(content, f); err != nil {
			return err
		}
		fmt.Fprintf(h, "%q %x\n", strings.TrimPrefix(path, root), content.Sum(nil))
		return nil
	})
	return fmt.Sprintf("%x", h.Sum(nil)), err
}

type windowsBackend struct {
	root   string
	policy pool.Policy
	offer  job.Capabilities
}

func (b *windowsBackend) Capabilities() job.Capabilities { return b.offer }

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
	if !has("worker") || !has("launcher") || !has("clang") || !has("clang++") {
		return nil, fmt.Errorf("install the Windows toolchain in %s (see docs/windows.md)", root)
	}
	id, err := fingerprint(ctx, root)
	if err != nil {
		return nil, err
	}
	b := &windowsBackend{root: root, policy: p, offer: strict("windows-lpac", id, "job-commit")}
	b.offer.Operations = []string{job.C, job.CPP, job.PreC, job.PreCPP, job.Link}
	if has("cmake") && has("mingw32-make") {
		b.offer.Operations = append(b.offer.Operations, job.CMake)
	}
	if has("rustc") {
		b.offer.Operations = append(b.offer.Operations, job.Lib, job.Entry, job.RustStart, job.RustLink, job.CargoLib)
		if has("cargo") {
			b.offer.Operations = append(b.offer.Operations, job.Cargo)
		}
	}
	probe, err := b.invoke(ctx, nil, 0, Services{})
	if err != nil {
		return nil, fmt.Errorf("Windows isolation probe: %w", err)
	}
	if string(probe) != "strict" {
		return nil, errors.New("invalid Windows isolation probe")
	}
	return b, nil
}

func (b *windowsBackend) Execute(ctx context.Context, slot int, j job.Job, svc Services) ([]byte, error) {
	if err := j.Validate(true); err != nil {
		return nil, err
	}
	if err := b.offer.Check(b.offer.Image, j.Kind); err != nil {
		return nil, err
	}
	data, err := json.Marshal(j)
	if err != nil {
		return nil, err
	}
	if !j.IsProject() {
		svc = Services{}
	}
	return b.invoke(ctx, data, j.OutputLimit(), svc)
}

func (b *windowsBackend) invoke(ctx context.Context, data []byte, limit int, svc Services) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(b.policy.Seconds)*time.Second)
	defer cancel()
	h, err := newJob(b.policy)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(h)
	sid, name, err := identity()
	if err != nil {
		return nil, err
	}
	defer windows.FreeSid(sid)
	defer deleteProfile.Call(uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(name))))
	dir, err := scratch(sid, name)
	if err != nil {
		return nil, fmt.Errorf("private workspace: %w", err)
	}
	defer os.RemoveAll(dir)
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
	if svc.Relay != nil || svc.Dependencies != nil {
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
		defer remote.ServeRelay(ctx, l, 17, svc.Relay, svc.Dependencies)()
		env = append(env, "CHICKEN_PIPE="+pipe)
		if svc.Relay != nil {
			env = append(env, "CHICKEN_DISTRIBUTE=1")
		}
	}
	return runProcess(ctx, h, sid, filepath.Join(bin, "worker.exe"), dir, args, env, data, limit)
}

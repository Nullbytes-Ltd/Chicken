package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
	"github.com/Nullbytes-Ltd/Chicken/internal/remote"
	"golang.org/x/sys/unix"
)

type macBackend struct {
	broker string
	policy pool.Policy
	offer  job.Capabilities
}

func SupportedAccount() bool { return os.Getuid() > 0 && os.Getuid() == os.Geteuid() }

func bundlePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(exe), "Chicken.app"), nil
}

func Installed(ctx context.Context) ([]string, error) {
	path, err := bundlePath()
	if err != nil {
		return nil, err
	}
	if _, err = os.Stat(filepath.Join(path, "Contents", "MacOS", "Broker")); err != nil {
		return nil, fmt.Errorf("build the macOS app with make macos: %w", err)
	}
	return []string{"native"}, nil
}

func (b *macBackend) Capabilities() job.Capabilities { return b.offer }

func openNative(ctx context.Context, p pool.Policy, platform string) (Backend, error) {
	if !SupportedAccount() || platform != "native" {
		return nil, errors.New("macOS requires a non-root account and the native platform")
	}
	path, err := bundlePath()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	verify := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--strict", "--deep", path)
	if out, err := verify.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("verify Chicken.app (make macos): %w: %s", err, out)
	}
	raw, err := os.ReadFile(filepath.Join(path, "Contents", "Resources", "toolchain.sha256"))
	if err != nil {
		return nil, err
	}
	image := strings.TrimSpace(string(raw))
	if !imageID.MatchString(image) {
		return nil, errors.New("invalid macOS toolchain fingerprint")
	}
	b := &macBackend{broker: filepath.Join(path, "Contents", "MacOS", "Broker"), policy: p,
		offer: job.Capabilities{Protocol: 1, Host: "darwin-" + runtime.GOARCH, Mode: "trusted", Backend: "macos-xpc", Image: image,
			Memory: "sampled-rss", Filesystem: true, Offline: true, Deadline: true, Operations: operations()}}
	probe, err := b.invoke(ctx, "probe", nil, 32, 0, Services{})
	if err != nil {
		return nil, fmt.Errorf("test XPC sandbox: %w", err)
	}
	if string(probe) != "sandboxed" {
		return nil, errors.New("invalid macOS sandbox probe")
	}
	return b, nil
}

func (b *macBackend) Execute(ctx context.Context, slot int, j job.Job, svc Services) ([]byte, error) {
	if err := b.policy.Validate(); err != nil {
		return nil, err
	}
	if err := b.offer.CheckFor(b.policy.Mode, b.offer.Image, j.Kind); err != nil {
		return nil, err
	}
	if err := j.Validate(true); err != nil {
		return nil, err
	}
	mode, count := "unit", 0
	if j.IsProject() {
		mode, count = "project", j.Project.Jobs
		if svc.Relay != nil {
			mode = "distributed"
		}
	}
	data, err := json.Marshal(j)
	if err != nil {
		return nil, err
	}
	return b.invoke(ctx, mode, data, j.OutputLimit(), count, svc)
}

func (b *macBackend) invoke(ctx context.Context, mode string, input []byte, limit, count int, svc Services) ([]byte, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(filepath.Join(dir, "chicken"), ".probe-")
	if err != nil {
		return nil, err
	}
	f.Close()
	defer os.Remove(f.Name())

	cpu, mem := b.policy.PerSlot()
	seconds := b.policy.Seconds
	if mode == "probe" {
		seconds = 10
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(seconds+3)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, b.broker, strconv.Itoa(seconds), strconv.Itoa(cpu), strconv.Itoa(mem), mode, f.Name())
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	cmd.Dir = "/"
	cmd.WaitDelay = 2 * time.Second
	out, diagnostics := capped{remaining: limit}, capped{remaining: job.MaxLog}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(input), &out, &diagnostics
	var receive *net.UnixConn
	if count > 0 {
		var send *os.File
		receive, send, err = relayPair()
		if err != nil {
			return nil, err
		}
		defer receive.Close()
		defer send.Close()
		cmd.ExtraFiles = []*os.File{send}
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	if receive != nil {
		cmd.ExtraFiles[0].Close()
		deadline, _ := ctx.Deadline()
		receive.SetReadDeadline(minTime(deadline, time.Now().Add(10*time.Second)))
		stop := context.AfterFunc(ctx, func() { receive.Close() })
		l, e := receiveRelay(receive)
		stop()
		if e != nil {
			cancel()
			_ = cmd.Wait()
			return nil, fmt.Errorf("XPC project relay: %w: %s", e, diagnostics.buf.String())
		}
		defer remote.ServeRelay(ctx, l, count, svc.Relay, svc.Dependencies)()
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("XPC runner: %w: %s", err, diagnostics.buf.String())
	}
	if out.overflow || out.buf.Len() == 0 {
		return nil, errors.New("invalid XPC output size")
	}
	return out.buf.Bytes(), nil
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// The worker sends exactly one listener before any project code runs.
// Compile-only agents get neither the relay descriptor nor a cache handler.
func relayPair() (*net.UnixConn, *os.File, error) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, nil, err
	}
	unix.CloseOnExec(pair[0])
	unix.CloseOnExec(pair[1])
	f := os.NewFile(uintptr(pair[0]), "receive")
	defer f.Close()
	c, err := net.FileConn(f)
	if err != nil {
		unix.Close(pair[1])
		return nil, nil, err
	}
	return c.(*net.UnixConn), os.NewFile(uintptr(pair[1]), "relay"), nil
}

func receiveRelay(c *net.UnixConn) (net.Listener, error) {
	rights := make([]byte, unix.CmsgSpace(4))
	_, n, flags, _, err := c.ReadMsgUnix(make([]byte, 1), rights)
	if err != nil {
		return nil, err
	}
	messages, err := unix.ParseSocketControlMessage(rights[:n])
	if err != nil || len(messages) != 1 {
		return nil, errors.New("missing relay descriptor")
	}
	fds, err := unix.ParseUnixRights(&messages[0])
	if err != nil {
		return nil, err
	}
	for _, fd := range fds {
		defer unix.Close(fd)
	}
	if len(fds) != 1 || flags&unix.MSG_CTRUNC != 0 {
		return nil, errors.New("invalid relay descriptors")
	}
	fd := fds[0]
	unix.CloseOnExec(fd)
	addr, err := unix.Getsockname(fd)
	if _, ok := addr.(*unix.SockaddrUnix); err != nil || !ok {
		return nil, errors.New("relay must be a Unix socket")
	}
	dup, err := unix.Dup(fd)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(dup), "listener")
	defer f.Close()
	return net.FileListener(f)
}

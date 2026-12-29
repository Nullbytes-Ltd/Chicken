// Package sandbox is the sole host-side execution path.
package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
	"github.com/Nullbytes-Ltd/Chicken/internal/remote"
)

var platformName = regexp.MustCompile("^[a-z][a-z0-9-]{0,47}$")

func imageFor(platform string) (string, error) {
	if platform == "native" {
		return "localhost/chicken:1", nil
	}
	if !platformName.MatchString(platform) {
		return "", errors.New("invalid platform name (use lowercase letters, digits and hyphens)")
	}
	return "localhost/chicken-" + platform + ":1", nil
}

func podmanInstalled(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "podman", "--remote=false", "images", "--format", "{{.Repository}}:{{.Tag}}").Output()
	if err != nil {
		return nil, fmt.Errorf("list local Podman images: %w", err)
	}
	return installedNames(string(out)), nil
}

func installedNames(tags string) []string {
	var names []string
	for _, tag := range strings.Fields(tags) {
		name := strings.TrimSuffix(strings.TrimPrefix(tag, "localhost/chicken-"), ":1")
		if tag == "localhost/chicken:1" {
			name = "native"
		}
		if valid, err := imageFor(name); err == nil && valid == tag {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

var imageID = regexp.MustCompile("^[0-9a-f]{64}$")

type Runtime struct {
	ID     string
	Policy pool.Policy
	path   string
}

func Open(ctx context.Context, p pool.Policy) (*Runtime, error) {
	return openPodman(ctx, p, "native")
}

func (r *Runtime) Capabilities() job.Capabilities {
	c := strict("rootless-podman", r.ID, "cgroup-v2")
	c.MaxPreprocessed = r.Policy.PreprocessedLimit()
	return c
}

func openPodman(ctx context.Context, p pool.Policy, platform string) (*Runtime, error) {
	imageTag, err := imageFor(platform)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "linux" || os.Geteuid() <= 0 || os.Getuid() <= 0 {
		return nil, errors.New("use a non-root account on Linux")
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	path, err := exec.LookPath("podman")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	info, err := exec.CommandContext(ctx, path, "--remote=false", "info", "--format", "json").Output()
	if err != nil {
		return nil, fmt.Errorf("podman info: %w", err)
	}
	var probe struct {
		Host struct {
			Security      struct{ Rootless bool }
			CgroupVersion string
		}
	}
	if err = json.Unmarshal(info, &probe); err != nil || !probe.Host.Security.Rootless || probe.Host.CgroupVersion != "v2" {
		return nil, errors.New("require local rootless Podman with cgroup v2")
	}
	id, err := exec.CommandContext(ctx, path, "--remote=false", "image", "inspect", "--format", "{{.Id}}", imageTag).Output()
	if err != nil {
		return nil, fmt.Errorf("missing platform image %s (see make platforms): %w", imageTag, err)
	}
	digest := strings.TrimPrefix(strings.TrimSpace(string(id)), "sha256:")
	if !imageID.MatchString(digest) {
		return nil, errors.New("invalid local image ID")
	}
	return &Runtime{ID: digest, path: path, Policy: p}, nil
}

func (r *Runtime) args(slot int, cid string) []string {
	cpu, mem := r.Policy.PerSlot()
	return []string{
		"--remote=false", "run", "--rm", "--interactive", "--pull=never", "--log-driver=none",
		"--name=chicken-slot-" + strconv.Itoa(slot), "--cidfile=" + cid,
		"--user=65534:65534", "--network=none", "--http-proxy=false", "--no-hosts",
		"--read-only", "--read-only-tmpfs=false", "--tmpfs=/tmp:rw,nosuid,nodev,noexec,size=128m,mode=1777",
		"--cap-drop=ALL", "--security-opt=no-new-privileges", "--cgroupns=private",
		"--pids-limit=64", "--cpu-shares=16", "--cpu-period=100000", "--cpu-quota=" + strconv.Itoa(cpu*100),
		fmt.Sprintf("--memory=%dm", mem), fmt.Sprintf("--memory-swap=%dm", mem+16),
		"--timeout=" + strconv.Itoa(r.Policy.Seconds), "--stop-timeout=1",
		r.ID, strconv.Itoa(cpu), strconv.Itoa(mem),
	}
}

type capped struct {
	// Do not embed Buffer. Its promoted ReadFrom would let io.Copy
	// bypass Write when draining compiler pipes.
	buf       bytes.Buffer
	remaining int
	overflow  bool
}

// Keep draining after the cap. A chatty compiler cannot grow host logs.
func (w *capped) Write(b []byte) (int, error) {
	n := min(len(b), w.remaining)
	w.buf.Write(b[:n])
	w.remaining -= n
	if n < len(b) {
		w.overflow = true
	}
	return len(b), nil
}

func (r *Runtime) Execute(ctx context.Context, slot int, j job.Job, svc Services) ([]byte, error) {
	data, err := workerInput(r.Policy, j)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "chicken-cid-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	cid := filepath.Join(dir, "container")
	args := r.args(slot, cid)
	if j.IsProject() {
		// Native build systems need to execute probes and build scripts.
		// The separate executable scratch mount only exists on the initiator.
		extra := []string{"--tmpfs=/build:rw,nosuid,nodev,exec,size=384m,mode=1777"}
		if svc.Relay != nil {
			extra = append(extra, "--env=CHICKEN_DISTRIBUTE=1")
		}
		if svc.Relay != nil || svc.Dependencies != nil {
			relayDir, closeRelay, err := remote.ListenRelay(ctx, dir, j.Project.Jobs, svc.Relay, svc.Dependencies)
			if err != nil {
				return nil, err
			}
			defer closeRelay()
			extra = append(extra, "--volume="+relayDir+":"+job.RelayDir+":ro,Z")
		}
		n := len(args) - 3
		args = append(append(args[:n:n], extra...), args[n:]...)
		args = append(args, "project")
	}
	cmd := exec.CommandContext(ctx, r.path, args...)
	cmd.WaitDelay = 2 * time.Second
	var logbuf = capped{remaining: job.MaxLog}
	var artifact = capped{remaining: j.OutputLimit()}
	cmd.Stdin = data
	cmd.Stdout = &artifact
	cmd.Stderr = &logbuf
	err = cmd.Run()
	if ctx.Err() != nil {
		// Kill only our own container. The runtime deadline and unique slot
		// name still bound it if the podman client or agent dies abruptly.
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if raw, e := os.ReadFile(cid); e == nil && imageID.MatchString(strings.TrimSpace(string(raw))) {
			_ = exec.CommandContext(cleanup, r.path, "--remote=false", "rm", "--ignore", "--force", strings.TrimSpace(string(raw))).Run()
		}
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("sandbox %w: %s", err, strings.TrimSpace(logbuf.buf.String()))
	}
	if artifact.overflow {
		return nil, errors.New("oversize artifact")
	}
	return artifact.buf.Bytes(), nil
}

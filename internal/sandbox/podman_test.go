package sandbox

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
)

func TestPlatformImage(t *testing.T) {
	tags := "localhost/chicken:1\nlocalhost/chicken-lab-soc:1\ndocker.io/test/chicken-other:1\nlocalhost/chicken-lab:old"
	if got := installedNames(tags); !slices.Equal(got, []string{"lab-soc", "native"}) {
		t.Error(got)
	}
	for name, want := range map[string]string{"native": "localhost/chicken:1", "linux-arm64": "localhost/chicken-linux-arm64:1", "my-board-9": "localhost/chicken-my-board-9:1"} {
		if got, err := imageFor(name); err != nil || got != want {
			t.Error(got, err)
		}
	}
	for _, name := range []string{"", "--privileged", "X", "../../etc", "repo/evil", "platform:2", "x@sha256:abc", strings.Repeat("x", 49)} {
		if _, err := imageFor(name); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
}

func TestPodmanRestrictions(t *testing.T) {
	r := Runtime{Policy: pool.Default, ID: "image"}
	args := r.args(0, "id")
	for _, v := range []string{"--network=none", "--read-only", "--user=65534:65534", "--security-opt=no-new-privileges", "--cap-drop=ALL", "--cpu-quota=50000", "--memory=768m", "--timeout=45", "--pids-limit=64", "--pull=never", "--http-proxy=false", "--cgroupns=private"} {
		if !slices.Contains(args, v) {
			t.Errorf("missing %s", v)
		}
	}
	w := capped{remaining: 3}
	if _, err := io.Copy(&w, io.LimitReader(strings.NewReader("abcd"), 4)); err != nil {
		t.Fatal(err)
	}
	w.Write([]byte("xyz"))
	if !w.overflow || w.buf.String() != "abc" {
		t.Fatal("unbounded output")
	}
}

func TestRealWorker(t *testing.T) {
	if os.Getenv("CHICKEN_INTEGRATION") != "1" {
		t.Skip("requires make image and rootless Podman")
	}
	ctx := context.Background()
	r, err := Open(ctx, pool.Default)
	if err != nil {
		t.Fatal(err)
	}
	j := job.Job{Kind: job.C, Input: job.File{Name: "example.c", Data: []byte("int main(void){return 0;}")}}
	b, err := r.Execute(ctx, 0, j, Services{})
	if err != nil || len(b) < 4 || string(b[:4]) != "\x7fELF" {
		t.Fatalf("compile failed: %v", err)
	}
	// Ask the worker to require tighter limits than the runtime actually set.
	// It must reject the environment even before reading the job.
	args := r.args(0, filepath.Join(t.TempDir(), "cid"))
	args[len(args)-2] = "250"
	msg, err := exec.CommandContext(ctx, r.path, args...).CombinedOutput()
	if err == nil || !strings.Contains(string(msg), "CPU quota not applied") {
		t.Fatalf("unverified controller: %v %s", err, msg)
	}
}

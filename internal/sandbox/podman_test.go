package sandbox

import (
	"context"
	"os"
	"slices"
	"testing"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
)

func TestPodmanRestrictions(t *testing.T) {
	r := Runtime{Policy: pool.Default, ID: "image"}
	args := r.args(0, "id")
	for _, v := range []string{"--network=none", "--read-only", "--user=65534:65534", "--security-opt=no-new-privileges", "--cap-drop=ALL", "--cpu-quota=50000", "--memory=768m", "--timeout=45", "--pids-limit=64", "--pull=never", "--http-proxy=false", "--cgroupns=private"} {
		if !slices.Contains(args, v) {
			t.Errorf("missing %s", v)
		}
	}
	w := capped{remaining: 3}
	w.Write([]byte("abcd"))
	w.Write([]byte("xyz"))
	if !w.overflow || w.String() != "abc" {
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
	b, err := r.Execute(ctx, 0, j)
	if err != nil || len(b) < 4 || string(b[:4]) != "\x7fELF" {
		t.Fatalf("compile failed: %v", err)
	}
}

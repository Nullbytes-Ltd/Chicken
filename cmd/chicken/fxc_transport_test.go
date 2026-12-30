//go:build !fxc_runner

// Synthetic transport fixtures are excluded from owner-staged runner binaries.
package main

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
	"github.com/Nullbytes-Ltd/Chicken/internal/remote"
)

const smokeFXC = "nul-filter-v3:signed-fxc:" +
	"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa:" +
	"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb:2x2"

func smokeFiles(first, second []byte) (io.Reader, int, error) {
	return job.JoinFilterFiles([]io.Reader{bytes.NewReader(first), bytes.NewReader(second)},
		[]int64{int64(len(first)), int64(len(second))}, pool.Default.FilterLimit())
}

func smokeWorker(ctx context.Context, address string, id remote.Identity, marker [13]byte) error {
	caps := job.Capabilities{Host: "windows-amd64", Backend: "windows-lpac", WindowsNUL: "native",
		Protocol: 1, Image: "simulation", Mode: "strict", Memory: "job-commit", CPUCap: true, Offline: true,
		Filesystem: true, ProcessCap: true, KillTree: true, Deadline: true,
		Operations: []string{smokeFXC}, MaxFilter: pool.Default.FilterLimit()}
	return serveFXCOnce(ctx, address, id, caps, pool.Default, smokeFXC, marker, func(_ context.Context, j job.Job) job.Result {
		var source, metadata bytes.Buffer
		if j.CopyFilterInputs([]io.Writer{&source, &metadata}) != nil || source.String() != "fixture" || metadata.Len() != 13 {
			return job.Result{Error: "invalid simulated inputs"}
		}
		wire, _, err := smokeFiles(append([]byte("DXBCPRIV\x0d\x00\x00\x00"), metadata.Bytes()...), []byte("ps_5_0"))
		if err != nil {
			return job.Result{Error: err.Error()}
		}
		data, err := io.ReadAll(wire)
		if err != nil {
			return job.Result{Error: err.Error()}
		}
		return job.Result{Data: data, Credits: 4}
	})
}

func smokeClient(t *testing.T, ctx context.Context, address string, id remote.Identity, marker [13]byte) job.Result {
	t.Helper()
	if err := waitFXCListener(ctx, address); err != nil {
		t.Fatal(err)
	}
	client, err := remote.FilterClient("https://"+address, id, "simulation", pool.Default, smokeFXC)
	if err != nil {
		t.Fatal(err)
	}
	wire, size, err := smokeFiles([]byte("fixture"), marker[:])
	if err != nil {
		t.Fatal(err)
	}
	j, err := job.StreamFilter(smokeFXC, size, pool.Default.FilterLimit(), wire)
	if err != nil {
		t.Fatal(err)
	}
	return client(ctx, j)
}

func TestFXCSessionTransport(t *testing.T) {
	for _, name := range []string{"same run", "stale run"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			addr, id := fxcLoopbackIdentity(t)
			done := make(chan error, 1)
			go func() { done <- smokeWorker(ctx, addr, id, fxcMarker("same run")) }()
			res := smokeClient(t, ctx, addr, id, fxcMarker(name))
			err := <-done
			if name == "same run" {
				if err != nil || res.Error != "" || res.Credits != 4 || len(res.Data) == 0 {
					t.Fatal("paired session failed", res.Error, err)
				}
			} else if err == nil || res.Error != "unexpected FXC result or workflow run" || len(res.Data) != 0 {
				t.Fatal("stale run was not rejected by both sides", res.Error, err)
			}
		})
	}
}

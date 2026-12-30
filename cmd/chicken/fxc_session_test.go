package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"net"
	"sync/atomic"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
	"github.com/Nullbytes-Ltd/Chicken/internal/remote"
)

// Use the existing FXC private-data input to correlate both jobs. This
// identifies a run, not a credential. The normal mTLS handshake is mandatory.
func fxcMarker(session string) [13]byte {
	sum := sha256.Sum256([]byte("chicken-fxc:" + session))
	return [13]byte(sum[:13])
}

// Only wait for a listener. The CLI authenticates the peer and checks the
// offer before upload. Never retry a compilation or a credit reservation.
func waitFXCListener(ctx context.Context, address string) error {
	dialer := net.Dialer{Timeout: 2 * time.Second}
	for {
		conn, err := dialer.DialContext(ctx, "tcp", address)
		if err == nil {
			conn.Close()
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// Restrict the regular agent transport to one approved filter invocation.
// Serve drains the active response before returning from graceful shutdown.
func serveFXCOnce(ctx context.Context, address string, id remote.Identity, caps job.Capabilities,
	policy pool.Policy, kind string, marker [13]byte, run remote.Runner) error {
	name, _, ok := job.NULFilter(kind)
	n, m := job.FilterCounts(kind)
	if !ok || name != "signed-fxc" || n != 2 || m != 2 || policy.Mode != "strict" ||
		policy.AllowBusy || caps.Check(caps.Image, kind) != nil || caps.MaxFilter != policy.FilterLimit() {
		return errors.New("expected approved native-NUL Strict FXC worker with host pressure checks")
	}
	caps.Operations = []string{kind}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var claimed, completed atomic.Bool
	err := remote.Serve(ctx, address, id, caps, policy, func(ctx context.Context, j job.Job) job.Result {
		if j.Kind != kind || !claimed.CompareAndSwap(false, true) {
			return job.Result{Error: "FXC test accepts one request"}
		}
		defer stop()
		result := run(ctx, j)
		if result.Error != "" {
			return result
		}
		files, err := job.FilterOutputs(kind, result.Data)
		priv := append([]byte("PRIV\x0d\x00\x00\x00"), marker[:]...)
		if err != nil || result.Credits <= 0 || !bytes.HasPrefix(files[0], []byte("DXBC")) ||
			!bytes.Contains(files[0], priv) || !bytes.Contains(files[1], []byte("ps_5_0")) {
			return job.Result{Error: "unexpected FXC result or workflow run", Credits: result.Credits}
		}
		completed.Store(true)
		return result
	})
	if err != nil {
		return err
	}
	if !completed.Load() {
		return errors.New("no successful signed FXC invocation for this run")
	}
	return nil
}

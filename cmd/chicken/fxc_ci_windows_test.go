package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
	"github.com/Nullbytes-Ltd/Chicken/internal/remote"
	"github.com/Nullbytes-Ltd/Chicken/internal/sandbox"
)

// Only test/prepare-windows-fxc-ci.ps1 sets these at link time. A repository
// checkout or an environment variable cannot opt an ordinary test binary in.
var fxcRevision, fxcRole, fxcPeer string

func runFXCRunner(t *testing.T, role string) {
	t.Helper()
	runID := os.Getenv("GITHUB_RUN_ID")
	if (role != "worker" && role != "initiator") || role != fxcRole ||
		!regexp.MustCompile("^[0-9a-f]{40}$").MatchString(fxcRevision) || os.Getenv("GITHUB_SHA") != fxcRevision ||
		os.Getenv("GITHUB_REPOSITORY") != "Nullbytes-Ltd/Chicken" || os.Getenv("GITHUB_REF") != "refs/heads/main" ||
		os.Getenv("GITHUB_EVENT_NAME") != "workflow_dispatch" || os.Getenv("GITHUB_RUN_ATTEMPT") != "1" ||
		!regexp.MustCompile("^[1-9][0-9]+$").MatchString(runID) {
		t.Fatal("expected a fresh approved main dispatch for this staged revision and runner role")
	}
	home, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "chicken")
	p, err := pool.Open(dir)
	if err != nil || p.Policy.Mode != "strict" || p.Policy.AllowBusy || !sandbox.SupportedAccount() {
		t.Fatal("requires a non-elevated Strict test pool with host pressure checks enabled")
	}
	identity := filepath.Join(dir, "fxc-ci", "identity")
	id := remote.Identity{
		CA: filepath.Join(identity, "ca.pem"), Cert: filepath.Join(identity, "cert.pem"), Key: filepath.Join(identity, "key.pem"),
	}
	for _, path := range []string{id.CA, id.Cert, id.Key} {
		if f, err := os.Lstat(path); err != nil || !f.Mode().IsRegular() {
			t.Fatal("missing local FXC runner identity")
		}
	}
	marker := fxcMarker(fxcRevision + "/" + runID)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	kind := requireSignedFXC(t)
	if role == "initiator" {
		t.Setenv("CHICKEN_TEST_FXC_CA", id.CA)
		t.Setenv("CHICKEN_TEST_FXC_CERT", id.Cert)
		t.Setenv("CHICKEN_TEST_FXC_KEY", id.Key)
		runFXCInitiator(t, ctx, fxcPeer, &marker)
		return
	}
	local, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	if err := checkFXCAddress(fxcPeer, local, true); err != nil {
		t.Fatal(err)
	}
	if err := serveWindowsFXC(ctx, strings.TrimPrefix(fxcPeer, "https://"), id, p, kind, marker); err != nil {
		t.Fatal(err)
	}
}

// The same host-owned policy, admission, signing pins, live token checks
// and Job Object as the CLI agent. No compiler lanes or project services.
func serveWindowsFXC(ctx context.Context, address string, id remote.Identity, p *pool.Pool, kind string, marker [13]byte) error {
	b, err := sandbox.OpenFor(ctx, p.Policy, "native")
	if err != nil {
		return err
	}
	filters, ok := b.(interface {
		ConfigureFilter(string, bool) (string, error)
	})
	if !ok {
		return errors.New("missing LPAC signed filter support")
	}
	if approved, err := filters.ConfigureFilter("signed-fxc", true); err != nil || approved != kind {
		return errors.New("expected the approved signed-fxc tool and native NUL")
	}
	return serveFXCOnce(ctx, address, id, b.Capabilities(), p.Policy, kind, marker, func(ctx context.Context, j job.Job) job.Result {
		return p.Run(ctx, j, func(ctx context.Context, slot int, j job.Job) ([]byte, error) {
			return b.Execute(ctx, slot, j, sandbox.Services{})
		})
	})
}

// Exercise the CI agent on a single native-NUL test host, separately
// from the two-host acceptance test. Never bind a non-loopback address.
func TestWindowsFXCSessionLoopback(t *testing.T) {
	if os.Getenv("CHICKEN_TEST_CLI") != "1" || os.Getenv("CHICKEN_TEST_FILTER_CLI") != "1" || os.Getenv("CHICKEN_TEST_FXC") != "1" {
		t.Skip("requires staged FXC and an approved native-NUL loopback worker")
	}
	home, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	p, err := pool.Open(filepath.Join(home, "chicken"))
	if err != nil {
		t.Fatal(err)
	}
	kind := requireSignedFXC(t)
	addr, id := fxcLoopbackIdentity(t)
	marker := fxcMarker(t.Name())
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	done := make(chan error, 1)
	wait, cancelWait := context.WithCancel(ctx)
	defer cancelWait()
	go func() {
		done <- serveWindowsFXC(ctx, addr, id, p, kind, marker)
		cancelWait()
	}()
	if err := waitFXCListener(wait, addr); err != nil {
		t.Fatal("worker startup failed", err, <-done)
	}
	runFXCProject(t, ctx, "native", "https://"+addr, []string{"-ca", id.CA, "-cert", id.Cert, "-key", id.Key}, &marker)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

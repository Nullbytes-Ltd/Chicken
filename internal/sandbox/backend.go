package sandbox

import (
	"context"
	"net/http"
	"runtime"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
	"github.com/Nullbytes-Ltd/Chicken/internal/remote"
)

// Services are wired only on the initiating machine, never by a remote request.
type Services struct {
	Relay        remote.Runner
	Dependencies http.Handler
}

type Backend interface {
	Capabilities() job.Capabilities
	Execute(context.Context, int, job.Job, Services) ([]byte, error)
}

func OpenFor(ctx context.Context, p pool.Policy, platform string) (Backend, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	b, err := openNative(ctx, p, platform)
	if err != nil {
		return nil, err
	}
	offer := b.Capabilities()
	if err = offer.Check(offer.Image, ""); err != nil {
		return nil, err
	}
	return b, nil
}

func strict(backend, image, memory string) job.Capabilities {
	return job.Capabilities{Protocol: 1, Host: runtime.GOOS + "-" + runtime.GOARCH, Mode: "strict",
		Backend: backend, Image: image, Memory: memory, Filesystem: true, Offline: true, CPUCap: true,
		ProcessCap: true, KillTree: true, Deadline: true, Operations: []string{
			job.C, job.CPP, job.PreC, job.PreCPP, job.CargoLib, job.Entry, job.Lib, job.Link, job.RustStart, job.RustLink, job.Cargo, job.CMake}}
}

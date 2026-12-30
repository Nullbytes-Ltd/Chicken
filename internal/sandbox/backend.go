package sandbox

import (
	"context"
	"errors"
	"io"
	"net/http"
	"runtime"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
	"github.com/Nullbytes-Ltd/Chicken/internal/remote"
)

// Services are wired only on the initiating machine, never by a remote request.
type Services struct {
	Relay        remote.Runner
	Filters      map[string]remote.Runner
	Dependencies http.Handler
}

func workerInput(p pool.Policy, j job.Job) (io.Reader, error) {
	if j.Streamed() && j.Size() > p.PreprocessedLimit() {
		return nil, errors.New("preprocessed input exceeds slot budget")
	}
	return job.WorkerInput(j)
}

type Backend interface {
	Capabilities() job.Capabilities
	Execute(context.Context, int, job.Job, Services) ([]byte, error)
}

func OpenFor(ctx context.Context, p pool.Policy, platform string) (Backend, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	if runtime.GOOS == "darwin" && p.Mode != "trusted" {
		return nil, errors.New("Strict requires hard process-tree resource limits. Native macOS requires explicit owner approval via chicken trust -accept-best-effort-limits")
	}
	b, err := openNative(ctx, p, platform)
	if err != nil {
		return nil, err
	}
	offer := b.Capabilities()
	if err = offer.CheckFor(p.Mode, offer.Image, ""); err != nil {
		return nil, err
	}
	return b, nil
}

// Inspect reports actual capabilities even if local policy prohibits execution.
func Inspect(ctx context.Context, p pool.Policy, platform string) (job.Capabilities, error) {
	if err := p.Validate(); err != nil {
		return job.Capabilities{}, err
	}
	b, err := openNative(ctx, p, platform)
	if err != nil {
		return job.Capabilities{}, err
	}
	return b.Capabilities(), nil
}

func strict(backend, image, memory string) job.Capabilities {
	return job.Capabilities{Protocol: 1, Host: runtime.GOOS + "-" + runtime.GOARCH, Mode: "strict",
		Backend: backend, Image: image, Memory: memory, Filesystem: true, Offline: true, CPUCap: true,
		ProcessCap: true, KillTree: true, Deadline: true, Operations: operations()}
}
func operations() []string {
	return []string{job.C, job.CPP, job.PreC, job.PreCPP, job.CargoLib, job.Entry, job.Lib, job.Link, job.RustStart, job.RustLink, job.Cargo, job.CMake}
}

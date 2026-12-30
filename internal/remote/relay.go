package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

// ListenRelay exposes a per-build service socket to the initiating
// sandbox. Its parent directory is 0700 on the host. The nested directory
// and socket must be accessible to the container's subordinate UID.
func ListenRelay(ctx context.Context, parent string, count int, run Runner, downloads http.Handler) (string, func(), error) {
	dir := filepath.Join(parent, "relay")
	if err := os.Mkdir(dir, 0700); err != nil {
		return "", nil, err
	}
	path := filepath.Join(dir, filepath.Base(job.RelaySocket))
	l, err := net.Listen("unix", path)
	if err != nil {
		return "", nil, err
	}
	if err = os.Chmod(dir, 0711); err == nil {
		err = os.Chmod(path, 0666)
	}
	if err != nil {
		l.Close()
		return "", nil, err
	}
	return dir, ServeRelay(ctx, l, count, run, downloads, nil), nil
}

func ServeRelay(ctx context.Context, l net.Listener, count int, run Runner, downloads http.Handler, filters map[string]Runner) func() {
	ctx, cancel := context.WithCancel(ctx)
	mux := http.NewServeMux()
	var oversized atomic.Uint64
	if run != nil {
		mux.Handle("/compile", relayHandler(run))
		// This local-only counter accepts no payload or worker operation.
		mux.HandleFunc("POST /oversize", func(w http.ResponseWriter, r *http.Request) {
			if r.ContentLength != 0 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			oversized.Add(1)
			w.WriteHeader(http.StatusNoContent)
		})
	}
	if downloads != nil {
		mux.Handle("/deps", downloads)
	}
	if len(filters) != 0 {
		mux.Handle("POST /filter", filterHandler(filters))
	}
	s := &http.Server{
		BaseContext: func(net.Listener) context.Context { return ctx },
		ReadTimeout: 10 * time.Second, WriteTimeout: 340 * time.Second, MaxHeaderBytes: 4096,
		Handler: mux,
	}
	s.SetKeepAlivesEnabled(false)
	go s.Serve(projectListener{l, ctx, make(chan struct{}, count+1)})
	return func() {
		cancel()
		s.Close()
		l.Close()
		if n := oversized.Load(); n > 0 {
			unit := "unit"
			if n != 1 {
				unit = "units"
			}
			fmt.Fprintf(os.Stderr, "local  %d preprocessed %s exceeded %d MiB and stayed on the initiator\n", n, unit, job.MaxPreprocessed>>20)
		}
	}
}

// Keep this endpoint separate from the compiler scheduler, including its
// local fallback. Only the host's route table can select a peer.
func filterHandler(filters map[string]Runner) http.Handler {
	// Bound simultaneous large result buffers across all aliases in this project.
	slot := make(chan struct{}, 1)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, status := readCompileRequest(r, true)
		_, _, ok := job.NULFilter(req.Job.Kind)
		run := filters[req.Job.Kind]
		if status != 0 || !ok || run == nil {
			http.Error(w, "unapproved NUL filter", http.StatusBadRequest)
			return
		}
		if job.BinaryFilter(req.Job.Kind) {
			select {
			case slot <- struct{}{}:
				defer func() { <-slot }()
			case <-r.Context().Done():
				return
			}
			job.WriteFilterResult(w, run(r.Context(), req.Job), req.Job.OutputLimit())
			return
		}
		_ = json.NewEncoder(w).Encode(run(r.Context(), req.Job))
	})
}

// Cargo may run several scripts and rustc wrappers at once. Leave excess
// connections in the private listener's backlog while all project slots
// are busy. Public TLS listeners
// continue to reject excess connections before the handshake.
type projectListener struct {
	net.Listener
	ctx     context.Context
	permits chan struct{}
}

func (l projectListener) Accept() (net.Conn, error) {
	select {
	case <-l.ctx.Done():
		return nil, net.ErrClosed
	case l.permits <- struct{}{}:
	}
	release := func() { <-l.permits }
	c, err := l.Listener.Accept()
	if err != nil {
		release()
		return nil, err
	}
	return &limitedConn{Conn: c, release: release}, nil
}

func relayHandler(run Runner) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/compile" {
			http.NotFound(w, r)
			return
		}
		req, status := readCompileRequest(r, true)
		if status != 0 || !req.Job.IsUnit() {
			http.Error(w, "invalid compiler request", http.StatusBadRequest)
			return
		}
		j := req.Job
		result := run(r.Context(), j)
		// An explicit local lane uses the original invocation in the isolated
		// project container. Transport and compiler errors are never retried.
		if result.Error == "" && len(result.Data) == 0 {
			// A local lane or size refusal never forwarded this payload.
			// Drain only the fixed, bounded frame before replying.
			if j.Streamed() {
				if err := j.CopySource(io.Discard); err != nil {
					http.Error(w, "incomplete preprocessed unit", http.StatusBadRequest)
					return
				}
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	})
}

package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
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
	return dir, ServeRelay(ctx, l, count, run, downloads), nil
}

func ServeRelay(ctx context.Context, l net.Listener, count int, run Runner, downloads http.Handler) func() {
	ctx, cancel := context.WithCancel(ctx)
	mux := http.NewServeMux()
	if run != nil {
		mux.Handle("/compile", relayHandler(run))
	}
	if downloads != nil {
		mux.Handle("/deps", downloads)
	}
	s := &http.Server{
		BaseContext: func(net.Listener) context.Context { return ctx },
		ReadTimeout: 10 * time.Second, WriteTimeout: 340 * time.Second, MaxHeaderBytes: 4096,
		Handler: mux,
	}
	s.SetKeepAlivesEnabled(false)
	go s.Serve(limitedListener{l, make(chan struct{}, count+1)})
	return func() { cancel(); s.Close(); l.Close() }
}

func relayHandler(run Runner) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/compile" {
			http.NotFound(w, r)
			return
		}
		b, err := job.Read(r.Body, job.MaxWire)
		var j job.Job
		if err != nil || bytes.Count(b, []byte(",")) > 3*job.MaxFiles+16 || job.Decode(b, &j) != nil || !j.IsUnit() || j.Validate(false) != nil {
			http.Error(w, "invalid compiler request", http.StatusBadRequest)
			return
		}
		result := run(r.Context(), j)
		// An explicit local lane uses the original invocation in the isolated
		// project container. Transport and compiler errors are never retried.
		if result.Error == "" && len(result.Data) == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	})
}

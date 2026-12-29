package remote

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
)

func streamOffer() job.Capabilities {
	return job.Capabilities{Host: "linux-amd64", Backend: "test", Protocol: 1, Mode: "strict", Image: "test", Memory: "cgroup-v2",
		CPUCap: true, Offline: true, Filesystem: true, KillTree: true, Deadline: true, ProcessCap: true,
		Operations: []string{job.PreC, job.PreCPP}, MaxPreprocessed: job.MaxPreprocessed}
}

func TestStreamNegotiation(t *testing.T) {
	for _, limit := range []int{0, job.MaxInput, 16 << 20, job.MaxPreprocessed, job.MaxPreprocessed + 1} {
		offer := streamOffer()
		offer.MaxPreprocessed = limit
		s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.ContentLength != 0 {
				t.Error("unexpected upload")
			}
			json.NewEncoder(w).Encode(offer)
		}))
		digest, err := negotiateSize(context.Background(), s.Client(), s.URL, offer.Image, job.PreCPP, "strict", 17<<20)
		s.Close()
		switch {
		case limit > job.MaxPreprocessed:
			if err == nil || errors.Is(err, errStreamLimit) {
				t.Fatal("invalid offer treated as local fallback")
			}
		case limit < 17<<20:
			if !errors.Is(err, errStreamLimit) || digest != "" {
				t.Fatal("worker limit ignored", limit, err)
			}
		default:
			if err != nil || digest != offer.Digest() {
				t.Fatal(limit, err)
			}
		}
	}
}

func TestStreamAgentAdmission(t *testing.T) {
	offer := streamOffer()
	policy := pool.Default
	policy.Memory = 256
	src := bytes.Repeat([]byte("x"), job.MaxInput+1)
	calls := 0
	h := handler(offer, policy, func(ctx context.Context, j job.Job) job.Result {
		calls++
		if !j.Streamed() || j.Size() != len(src) || j.Kind != job.PreCPP || j.CopySource(io.Discard) != nil {
			t.Fatal("bad streamed job")
		}
		return job.Result{Data: []byte("object")}
	})
	send := func(size int, modify func(*http.Request)) int {
		j, err := job.StreamUnit(job.PreCPP, []string{"-O2"}, size, bytes.NewReader(src))
		if err != nil {
			t.Fatal(err)
		}
		r, err := job.CompileRequest(context.Background(), endpoint, job.Request{Job: j, Image: offer.Image, Offer: offer.Digest()})
		if err != nil {
			t.Fatal(err)
		}
		r.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{}}}}
		if modify != nil {
			modify(r)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if send(len(src), nil) != 200 || calls != 1 {
		t.Fatal("eligible job rejected")
	}
	if send(17<<20, nil) != 413 {
		t.Fatal("server ignored per-slot budget")
	}
	if send(len(src), func(r *http.Request) { r.TLS = nil }) != 401 {
		t.Fatal("missing certificate accepted")
	}
	if send(len(src), func(r *http.Request) { r.ContentLength = -1 }) != 411 {
		t.Fatal("unbounded input accepted")
	}
	if send(len(src), func(r *http.Request) { r.ContentLength++ }) != 400 {
		t.Fatal("wrong envelope size accepted")
	}
	if send(len(src), func(r *http.Request) { r.Header.Set("Content-Encoding", "gzip") }) != 415 {
		t.Fatal("encoded stream accepted")
	}
	offer.MaxPreprocessed = 8 << 20
	if send(len(src), nil) != 409 || calls != 1 {
		t.Fatal("stale offer or invalid stream reached pool")
	}
}

func TestStreamRelayLocal(t *testing.T) {
	h := relayHandler(func(ctx context.Context, j job.Job) job.Result { return job.Result{} })
	for _, n := range []int{job.MaxInput + 1, 10} {
		j, err := job.StreamUnit(job.PreC, nil, job.MaxInput+1, strings.NewReader(strings.Repeat("x", n)))
		if err != nil {
			t.Fatal(err)
		}
		r, err := job.CompileRequest(context.Background(), "/compile", job.Request{Job: j})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if (w.Code == 204) != (n == job.MaxInput+1) {
			t.Fatal("local lane mishandled stream", n, w.Code)
		}
	}
}

package remote

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
)

func filterFixture() (job.Capabilities, job.Job) {
	kind := "nul-filter-v1:vendor:" + strings.Repeat("a", 64)
	return job.Capabilities{Host: "windows-amd64", Backend: "windows-lpac", Protocol: 1, Mode: "strict", Image: "sdk",
		Memory: "job-commit", CPUCap: true, Offline: true, Filesystem: true, KillTree: true, Deadline: true, ProcessCap: true,
		WindowsNUL: "native", Operations: []string{job.C, kind}}, job.Job{Kind: kind, Input: job.File{Name: "stdin", Data: []byte("private data")}}
}

func TestFilterPreflight(t *testing.T) {
	for name, change := range map[string]func(*job.Capabilities){
		"unapproved":              func(c *job.Capabilities) { c.Operations = []string{job.C} },
		"different pin":           func(c *job.Capabilities) { c.Operations[1] = "nul-filter-v1:vendor:" + strings.Repeat("b", 64) },
		"private":                 func(c *job.Capabilities) { c.WindowsNUL = "private" },
		"unknown":                 func(c *job.Capabilities) { c.WindowsNUL = "" },
		"wrong OS":                func(c *job.Capabilities) { c.Host = "linux-amd64" },
		"wrong backend":           func(c *job.Capabilities) { c.Backend = "podman" },
		"wrong memory":            func(c *job.Capabilities) { c.Memory = "cgroup-v2" },
		"wrong image":             func(c *job.Capabilities) { c.Image = "other" },
		"trusted":                 func(c *job.Capabilities) { c.Mode = "trusted" },
		"online":                  func(c *job.Capabilities) { c.Offline = false },
		"no CPU limit":            func(c *job.Capabilities) { c.CPUCap = false },
		"no process limit":        func(c *job.Capabilities) { c.ProcessCap = false },
		"no deadline":             func(c *job.Capabilities) { c.Deadline = false },
		"no tree cleanup":         func(c *job.Capabilities) { c.KillTree = false },
		"no filesystem isolation": func(c *job.Capabilities) { c.Filesystem = false },
	} {
		t.Run(name, func(t *testing.T) {
			c, j := filterFixture()
			change(&c)
			var probes, uploads atomic.Int32
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != discovery || r.ContentLength != 0 {
					uploads.Add(1)
				} else {
					probes.Add(1)
				}
				json.NewEncoder(w).Encode(c)
			}))
			defer s.Close()
			run := dispatch(s.Client(), s.URL, "sdk", pool.Default, j.Kind)
			if result := run(context.Background(), j); result.Error == "" || probes.Load() != 1 || uploads.Load() != 0 {
				t.Fatal("failed to reject before upload")
			}
		})
	}
}

func TestFilterBoundaries(t *testing.T) {
	c, j := filterFixture()
	if offer := publicOffer(c); offer.Digest() != c.Digest() {
		t.Fatal("missing approved native operation")
	}
	plain := c
	plain.Operations = []string{job.C, job.Link, job.Cargo, job.CMake}
	if offer := publicOffer(plain); offer.WindowsNUL != "" || len(offer.Operations) != 1 {
		t.Fatal("unexpected default disclosure or project support")
	}
	private := c
	private.WindowsNUL = "private"
	if offer := publicOffer(private); offer.WindowsNUL != "" || len(offer.Operations) != 1 {
		t.Fatal("private agent advertised filter")
	}

	ctx := context.Background()
	if result := dispatch(nil, "", "sdk", pool.Default, "")(ctx, j); result.Error == "" {
		t.Fatal("compiler lane accepted filter")
	}
	run := dispatch(nil, "", "sdk", pool.Default, j.Kind)
	other := j
	other.Kind = "nul-filter-v1:other:" + strings.Repeat("a", 64)
	for _, bad := range []job.Job{other, {Kind: job.C, Input: job.File{Name: "a.c"}}} {
		if result := run(ctx, bad); result.Error == "" {
			t.Fatal("filter lane accepted another operation")
		}
	}
	calls := 0
	execute := func(context.Context, job.Job) job.Result {
		calls++
		return job.Result{Credits: 1, Data: []byte("filtered")}
	}
	filters := filterHandler(map[string]Runner{j.Kind: execute})
	compiler := relayHandler(execute)
	post := func(h http.Handler, path string, body any) int {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", path, bytes.NewReader(data))
		req.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{}}}}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	if post(compiler, "/compile", j) != 400 || post(filters, "/filter", other) != 400 {
		t.Fatal("route crossover")
	}
	req := job.Request{Image: c.Image, Offer: c.Digest(), Job: j}
	for _, offer := range []job.Capabilities{plain, private} {
		req.Offer = offer.Digest()
		if post(handler(offer, pool.Default, execute), endpoint, req) != 409 {
			t.Fatal("agent accepted unapproved operation")
		}
	}
	h := handler(c, pool.Default, execute)
	if post(h, endpoint, req) != 409 {
		t.Fatal("accepted stale offer")
	}
	req.Offer = c.Digest()
	if calls != 0 || post(filters, "/filter", j) != 200 || post(h, endpoint, req) != 200 || calls != 2 {
		t.Fatal("approved dispatch failed")
	}
}

func TestFilterPayload(t *testing.T) {
	_, j := filterFixture()
	j.Input.Data = make([]byte, job.MaxInput)
	if err := j.Validate(false); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*job.Job){
		func(j *job.Job) { j.Input.Data = nil },
		func(j *job.Job) { j.Input.Data = make([]byte, job.MaxInput+1) },
		func(j *job.Job) { j.Input.Name = "run.bat" },
		func(j *job.Job) { j.Input.Executable = true },
		func(j *job.Job) { j.Flags = []string{"/c"} },
		func(j *job.Job) { j.Files = []job.File{{Name: "build.rs"}} },
		func(j *job.Job) { j.Project = &job.Options{Jobs: 1} },
		func(j *job.Job) { j.Kind = strings.Replace(j.Kind, "vendor", "../cmd", 1) },
		func(j *job.Job) { j.Kind = j.Kind[:len(j.Kind)-1] },
	} {
		bad := j
		change(&bad)
		if bad.Validate(false) == nil || bad.Validate(true) == nil {
			t.Fatal("invalid filter accepted")
		}
	}
}

func TestFilterStreamNegotiation(t *testing.T) {
	const mib = 1 << 20
	kind := "nul-filter-v2:vendor:" + strings.Repeat("a", 64) + ":" + strings.Repeat("b", 64)
	for _, tc := range []struct {
		name                   string
		worker, local, bytes   int
		wrongTemplate, allowed bool
	}{
		{"worker cap", 16, 32, 17, false, false},
		{"client cap", 32, 16, 17, false, false},
		{"missing budget", 0, 16, 9, false, false},
		{"wrong template", 32, 32, 9, true, false},
		{"smaller worker", 16, 32, 9, false, true},
		{"smaller client", 32, 16, 9, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			offer, _ := filterFixture()
			offer.MaxFilter = tc.worker * mib
			offer.Operations = []string{kind}
			if tc.wrongTemplate {
				offer.Operations = []string{kind[:len(kind)-1] + "c"}
			}
			client, worker := pool.Default, pool.Default
			client.Memory = tc.local * 16
			worker.Memory = max(256, tc.worker*16)
			var uploads atomic.Int32
			handler := handler(offer, worker, func(_ context.Context, j job.Job) job.Result {
				if j.Kind != kind || j.OutputLimit() != min(tc.worker, tc.local)*mib || j.Size() != tc.bytes*mib || j.CopySource(io.Discard) != nil {
					t.Error("invalid filter request or slot limit")
				}
				return job.Result{Credits: 42, Data: bytes.Repeat([]byte{7}, tc.bytes*mib)}
			})
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					uploads.Add(1)
				}
				r.TLS.VerifiedChains = [][]*x509.Certificate{{{}}}
				handler.ServeHTTP(w, r)
			}))
			defer s.Close()
			src := bytes.NewReader(make([]byte, tc.bytes*mib))
			j, err := job.StreamFilter(kind, src.Len(), job.MaxFilter, src)
			if err != nil {
				t.Fatal(err)
			}
			result := dispatch(s.Client(), s.URL, offer.Image, client, kind)(context.Background(), j)
			if !tc.allowed {
				if result.Error == "" || uploads.Load() != 0 || src.Len() != tc.bytes*mib {
					t.Fatal("payload sent before approval")
				}
			} else if result.Error != "" || uploads.Load() != 1 || result.Credits != 42 || len(result.Data) != tc.bytes*mib || result.Data[len(result.Data)-1] != 7 {
				t.Fatal("binary result failed", result.Error)
			}
		})
	}
}

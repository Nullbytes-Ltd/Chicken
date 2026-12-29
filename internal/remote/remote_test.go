package remote

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
)

func TestRemoteAdmission(t *testing.T) {
	calls := 0
	offer := job.Capabilities{Host: "linux", Backend: "test", Protocol: 1, Mode: "strict", Image: "abc", Memory: "cgroup-v2", CPUCap: true, Offline: true, Filesystem: true, KillTree: true, Deadline: true, ProcessCap: true, Operations: []string{job.C}}
	h := handler(offer, pool.Default, func(_ context.Context, j job.Job) job.Result {
		calls++
		return job.Result{Credits: 4, Data: []byte("object")}
	})
	send := func(auth bool, req []byte) int {
		r := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(req))
		if auth {
			r.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{}}}}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	j := job.Job{Kind: job.C, Input: job.File{Name: "a.c"}}
	data, _ := json.Marshal(job.Request{Image: "abc", Job: j, Offer: offer.Digest()})
	noOffer, _ := json.Marshal(job.Request{Image: "abc", Job: j})
	if send(true, noOffer) != 409 {
		t.Fatal("missing offer accepted")
	}
	if send(false, data) != 401 || send(true, data) != 200 {
		t.Fatal("authentication or compilation failed")
	}
	bad, _ := json.Marshal(job.Request{Image: "def", Job: j, Offer: offer.Digest()})
	if send(true, bad) != 409 {
		t.Fatal("wrong image accepted")
	}
	link, _ := json.Marshal(job.Request{Image: "abc", Job: job.Job{Kind: job.Link, Files: []job.File{{Name: "unit0.o"}}}})
	if send(true, link) != 400 {
		t.Fatal("remote link accepted")
	}
	if send(true, bytes.Repeat([]byte("X"), job.MaxWire+1)) != 413 {
		t.Fatal("oversized request accepted")
	}
	if send(true, []byte(`{"allow_busy":true}`)) != 400 || calls != 1 {
		t.Fatal("validation was bypassed")
	}
}

func TestProjectRelayBoundary(t *testing.T) {
	calls := 0
	h := relayHandler(func(context.Context, job.Job) job.Result { calls++; return job.Result{Data: []byte("object")} })
	post := func(j job.Job) int {
		b, err := json.Marshal(j)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/compile", bytes.NewReader(b))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	unit := job.Job{Kind: job.PreC, Input: job.File{Name: "unit.i", Data: []byte("int i;")}}
	if post(unit) != http.StatusOK {
		t.Fatal("valid unit rejected")
	}
	unit.Flags = []string{"-fplugin=test"}
	for _, bad := range []job.Job{unit, {Kind: job.CMake, Project: &job.Options{Jobs: 1}, Files: []job.File{{Name: "CMakeLists.txt"}}}, {Kind: job.Link, Files: []job.File{{Name: "unit0.o"}}}} {
		if post(bad) != http.StatusBadRequest {
			t.Fatal("invalid job reached relay")
		}
	}
	if calls != 1 {
		t.Fatal("unexpected dispatch")
	}
}

func TestNoPlaintextFallback(t *testing.T) {
	for _, s := range []string{"http://test", "https://host/path", "https://user:password@host", "https://host"} {
		if _, err := Client(s, Identity{}, "abc"); err == nil {
			t.Errorf("accepted %q without credentials", s)
		}
	}
}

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
)

func TestRemoteAdmission(t *testing.T) {
	calls := 0
	h := handler("abc", 1, func(_ context.Context, j job.Job) job.Result {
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
	data, _ := json.Marshal(job.Request{Image: "abc", Job: j})
	if send(false, data) != 401 || send(true, data) != 200 {
		t.Fatal("authentication or compilation failed")
	}
	bad, _ := json.Marshal(job.Request{Image: "def", Job: j})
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

func TestNoPlaintextFallback(t *testing.T) {
	for _, s := range []string{"http://test", "https://host/path", "https://user:password@host", "https://host"} {
		if _, err := Client(s, Identity{}, "abc"); err == nil {
			t.Errorf("accepted %q without credentials", s)
		}
	}
}

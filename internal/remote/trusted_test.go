package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

func TestTrustedRequiresLocalOptIn(t *testing.T) {
	offer := job.Capabilities{Host: "darwin-arm64", Backend: "macos-xpc", Protocol: 1, Mode: "trusted", Memory: "sampled-rss",
		Deadline: true, Filesystem: true, Offline: true, Image: "mac", Operations: []string{job.C}}
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != discovery || r.ContentLength != 0 {
			t.Error("source sent during discovery")
		}
		_ = json.NewEncoder(w).Encode(offer)
	}))
	defer s.Close()
	ctx := context.Background()
	if _, err := negotiate(ctx, s.Client(), s.URL, offer.Image, job.C); err == nil {
		t.Fatal("strict downgrade")
	}
	if digest, err := negotiateFor(ctx, s.Client(), s.URL, offer.Image, job.C, "trusted"); err != nil || digest != offer.Digest() {
		t.Fatal(digest, err)
	}
	for _, change := range []func(*job.Capabilities){
		func(c *job.Capabilities) { c.Offline = false }, func(c *job.Capabilities) { c.Filesystem = false },
		func(c *job.Capabilities) { c.Deadline = false }, func(c *job.Capabilities) { c.Backend = "shell" },
		func(c *job.Capabilities) { c.Mode = "strict" }, func(c *job.Capabilities) { c.Host = "linux-amd64" },
		func(c *job.Capabilities) { c.CPUCap = true }, func(c *job.Capabilities) { c.Memory = "unlimited" },
	} {
		c := offer
		change(&c)
		if c.CheckFor("trusted", offer.Image, job.C) == nil {
			t.Fatalf("invalid trusted offer %+v", c)
		}
	}
}

package remote

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

func TestStrictNegotiation(t *testing.T) {
	good := job.Capabilities{Host: "windows-amd64", Backend: "windows-lpac", Protocol: 1, Mode: "strict", Image: "abc", Memory: "job-commit", CPUCap: true, Offline: true, Filesystem: true, KillTree: true, Deadline: true, ProcessCap: true, Operations: []string{job.C}}
	for _, tc := range []struct {
		name   string
		change func(*job.Capabilities)
	}{
		{"protocol", func(c *job.Capabilities) { c.Protocol++ }},
		{"toolchain", func(c *job.Capabilities) { c.Image = "other" }},
		{"mode", func(c *job.Capabilities) { c.Mode = "trusted" }},
		{"memory", func(c *job.Capabilities) { c.Memory = "sampled" }},
		{"cpu", func(c *job.Capabilities) { c.CPUCap = false }},
		{"filesystem", func(c *job.Capabilities) { c.Filesystem = false }},
		{"network", func(c *job.Capabilities) { c.Offline = false }},
		{"tree", func(c *job.Capabilities) { c.KillTree = false }},
		{"processes", func(c *job.Capabilities) { c.ProcessCap = false }},
		{"deadline", func(c *job.Capabilities) { c.Deadline = false }},
		{"operation", func(c *job.Capabilities) { c.Operations = []string{job.CPP} }},
		{"valid", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			offer := good
			if tc.change != nil {
				tc.change(&offer)
			}
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != discovery || r.ContentLength != 0 {
					t.Error("unexpected request during preflight")
				}
				_ = json.NewEncoder(w).Encode(offer)
			}))
			defer s.Close()
			digest, err := negotiate(context.Background(), s.Client(), s.URL, good.Image, job.C)
			if tc.change == nil && (err != nil || digest != good.Digest()) {
				t.Fatal(err, digest)
			}
			if tc.change != nil && (err == nil || digest != "") {
				t.Error("invalid offer accepted")
			}
		})
	}
}

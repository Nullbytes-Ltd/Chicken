package remote

import (
	"bytes"
	"context"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
)

func TestFileSetDispatch(t *testing.T) {
	kind := "nul-filter-v3:vendor:" + strings.Repeat("a", 64) + ":" + strings.Repeat("b", 64) + ":2x2"
	for _, mode := range []string{"success", "changed layout", "changed template", "corrupt result", "private"} {
		t.Run(mode, func(t *testing.T) {
			offer, _ := filterFixture()
			offer.MaxFilter = 16 << 20
			offer.Operations = []string{kind}
			switch mode {
			case "changed layout":
				offer.Operations[0] = strings.Replace(kind, "2x2", "2x1", 1)
			case "changed template":
				offer.Operations[0] = strings.Replace(kind, ":bb", ":cb", 1)
			case "private":
				offer.WindowsNUL = "private"
			}
			var uploads atomic.Int32
			agent := handler(offer, pool.Default, func(_ context.Context, j job.Job) job.Result {
				var a, b bytes.Buffer
				if j.OutputLimit() != 16<<20 || j.CopyFilterInputs([]io.Writer{&a, &b}) != nil || a.String() != "a" || b.String() != "bc" {
					t.Error("input changed")
				}
				out := []byte{0, 0, 0, 2, 0, 0, 0, 1, 'b', 'c', 'a'}
				if mode == "corrupt result" {
					out[7] = 3
				}
				return job.Result{Credits: 7, Data: out}
			})
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" {
					uploads.Add(1)
				}
				r.TLS.VerifiedChains = [][]*x509.Certificate{{{}}}
				agent.ServeHTTP(w, r)
			}))
			defer s.Close()
			data := []byte{0, 0, 0, 1, 0, 0, 0, 2, 'a', 'b', 'c'}
			src := bytes.NewReader(data)
			j, err := job.StreamFilter(kind, len(data), job.MaxFilter, src)
			if err != nil {
				t.Fatal(err)
			}
			run := dispatch(s.Client(), s.URL, offer.Image, pool.Default, kind)
			result := run(context.Background(), j)
			switch mode {
			case "success":
				parts, err := job.FilterOutputs(kind, result.Data)
				if err != nil || result.Error != "" || uploads.Load() != 1 || result.Credits != 7 || string(parts[0]) != "bc" || string(parts[1]) != "a" {
					t.Fatal(result, err)
				}
			case "corrupt result":
				if result.Error == "" || result.Credits != 7 || len(result.Data) > 0 {
					t.Fatal("corrupt result exposed", result)
				}
			default:
				if result.Error == "" || uploads.Load() != 0 || src.Len() != 3 {
					t.Fatal("read or sent file contents without approval")
				}
			}
		})
	}
}

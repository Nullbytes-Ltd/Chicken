package job

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func filterID() string {
	return "nul-filter-v2:vendor:" + strings.Repeat("a", 64) + ":" + strings.Repeat("b", 64)
}

func TestSignedFilterFrame(t *testing.T) {
	kind := filterID()
	for _, bad := range []string{kind + "a", kind[:len(kind)-1], kind + ":more", strings.Replace(kind, "vendor", "../tool", 1), strings.Replace(kind, "v2", "v1", 1)} {
		if _, _, ok := NULFilter(bad); ok {
			t.Fatal("accepted invalid identity", bad)
		}
	}
	for _, size := range []int{-1, 0, MaxFilter + 1} {
		if _, err := StreamFilter(kind, size, MaxFilter, repeatedByte{}); err == nil {
			t.Fatal("accepted invalid input size")
		}
		if _, err := StreamFilter(kind, 1, size, repeatedByte{}); err == nil {
			t.Fatal("accepted invalid output size")
		}
	}
	for _, size := range []int{1, MaxInput, MaxInput + 1, MaxFilter} {
		j, err := StreamFilter(kind, size, MaxFilter, repeatedByte{})
		if err != nil {
			t.Fatal(err)
		}
		for _, change := range []func(*Job){
			func(j *Job) { j.Flags = []string{"/c"} },
			func(j *Job) { j.Files = []File{{Name: "build.rs"}} },
			func(j *Job) { j.Input.Name = "other" },
			func(j *Job) { j.Input.Data = []byte("inline") },
			func(j *Job) { j.Project = &Options{Jobs: 1} },
			func(j *Job) { j.CrateName = "crate" },
		} {
			bad := j
			change(&bad)
			if bad.Validate(false) == nil || bad.Validate(true) == nil {
				t.Fatal("accepted metadata")
			}
		}
		wire, n, err := Frame(Request{Job: j})
		if err != nil {
			t.Fatal(err)
		}
		r, err := ReadFrame(wire, n)
		if err != nil {
			t.Fatal(err)
		}
		in, err := WorkerInput(r.Job)
		if err != nil {
			t.Fatal(err)
		}
		w, err := ReadWorkerInput(in)
		if err != nil || w.Size() != size || w.OutputLimit() != MaxFilter || w.Kind != kind || w.CopySource(io.Discard) != nil {
			t.Fatal("changed frame", size, err)
		}
	}
	if (Job{Kind: kind}).Validate(false) == nil {
		t.Fatal("JSON fallback")
	}
	j, err := StreamFilter(kind, 4, 10, strings.NewReader("abc"))
	if err != nil || j.CopySource(io.Discard) == nil {
		t.Fatal("truncated transfer accepted")
	}
}

func TestFilterResultBoundaries(t *testing.T) {
	payload := []byte{0, 255, 1, 2}
	response := func() *http.Response {
		w := httptest.NewRecorder()
		WriteFilterResult(w, Result{Data: payload, Credits: 12}, 4)
		return w.Result()
	}
	if got := ReadFilterResult(response(), 4); !bytes.Equal(got.Data, payload) || got.Credits != 12 {
		t.Fatal("wrong artifact")
	}
	if got := ReadFilterResult(response(), 3); got.Error == "" {
		t.Fatal("output limit ignored")
	}
	for _, change := range []func(*http.Response){
		func(r *http.Response) { r.ContentLength = -1 },
		func(r *http.Response) { r.ContentLength++ },
		func(r *http.Response) { r.ContentLength-- },
		func(r *http.Response) { r.TransferEncoding = []string{"chunked"} },
		func(r *http.Response) { r.Header.Set("Content-Encoding", "gzip") },
		func(r *http.Response) { r.Header.Set("Chicken-Credits", "-1") },
		func(r *http.Response) { r.Header.Set("Content-Type", "application/json") },
		func(r *http.Response) { r.StatusCode = 204 },
	} {
		r := response()
		change(r)
		if result := ReadFilterResult(r, MaxFilter); result.Error == "" || result.Data != nil {
			t.Fatal("invalid reply produced output")
		}
	}
	w := httptest.NewRecorder()
	WriteFilterResult(w, Result{Data: payload, Credits: 3, Error: "failed"}, 4)
	if got := ReadFilterResult(w.Result(), 4); got.Error != "failed" || got.Credits != 3 || len(got.Data) > 0 {
		t.Fatal("lost worker error")
	}
}

package relay

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

// Re-exec just this test to exercise the real pipe and size cutoff.
func TestPreprocess(t *testing.T) {
	switch os.Getenv("CHICKEN_TEST_PREPROCESS") {
	case "valid":
		os.Stdout.WriteString("int value = 42;")
		os.Exit(0)
	case "oversized":
		os.Stdout.Write(bytes.Repeat([]byte("X"), job.MaxInput+100))
		os.Exit(0)
	case "failed":
		os.Exit(1)
	}
	for _, tc := range []struct {
		mode       string
		cpp        bool
		kind, name string
	}{
		{"valid", false, job.PreC, "unit.i"}, {"valid", true, job.PreCPP, "unit.ii"},
		{"oversized", true, "", ""}, {"failed", false, "", ""},
	} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestPreprocess$")
		cmd.Env = append(os.Environ(), "CHICKEN_TEST_PREPROCESS="+tc.mode)
		flags := []string{"-O2", "-ffunction-sections"}
		j, ok, err := Preprocess(context.Background(), cmd, tc.cpp, flags)
		if (err != nil) != (tc.mode == "failed") || ok != (tc.mode == "valid") {
			t.Fatal(tc.mode, err, ok)
		}
		if ok && (j.Kind != tc.kind || j.Input.Name != tc.name || string(j.Input.Data) != "int value = 42;" || !slices.Equal(j.Flags, flags) || j.Validate(false) != nil) {
			t.Fatal(j)
		}
	}
	for _, arg := range []string{"-I/private", "-DBASE=5", "-Xclang", "@file", "-o", "-ivfsoverlay", "--target=arbitrary"} {
		if _, ok, err := Preprocess(context.Background(), exec.Command("must-not-run"), false, []string{arg}); ok || err != nil {
			t.Fatalf("unapproved argument %s reached preprocessing", arg)
		}
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestCompilerReplies(t *testing.T) {
	unit := job.Job{Kind: job.PreC, Input: job.File{Name: "unit.i", Data: []byte("int i;")}}
	for _, tc := range []struct {
		status     int
		body, want string
		fail       bool
	}{
		{200, `{"data":"b2Jq"}`, "obj", false},
		{204, "", "", false},
		{0, "", "", true}, {503, "", "", true}, {200, `{}`, "", true},
		{200, `{"error":"compile failed"}`, "", true},
		{200, `{"data":"b2Jq","unexpected":true}`, "", true},
		{200, `{"data":"b2Jq"}{}`, "", true},
	} {
		calls := 0
		c := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.Method != "POST" || r.URL.String() != "http://chicken/compile" {
				t.Fatal(r.URL)
			}
			if tc.status == 0 {
				return nil, errors.New("connection failed")
			}
			return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})}
		data, err := compile(context.Background(), c, unit)
		if calls != 1 || string(data) != tc.want || (err != nil) != tc.fail {
			t.Fatal(tc, calls, data, err)
		}
		if _, err := compile(context.Background(), c, job.Job{Kind: job.Cargo}); err == nil || calls != 1 {
			t.Fatal("project sent to compile endpoint")
		}
	}
}

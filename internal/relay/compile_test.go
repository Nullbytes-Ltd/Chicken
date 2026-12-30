package relay

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/build"
	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/remote"
)

// Re-exec just this test to exercise the real pipe and size cutoff.
func TestPreprocess(t *testing.T) {
	switch os.Getenv("CHICKEN_TEST_PREPROCESS") {
	case "valid":
		os.Stdout.WriteString("int value = 42;")
		os.Exit(0)
	case "large", "late-failure":
		os.Stdout.Write(bytes.Repeat([]byte("X"), job.MaxInput+100))
		if os.Getenv("CHICKEN_TEST_PREPROCESS") == "late-failure" {
			os.Exit(1)
		}
		os.Exit(0)
	case "oversized":
		block := make([]byte, 64<<10)
		for i := 0; i <= job.MaxPreprocessed; i += len(block) {
			os.Stdout.Write(block)
		}
		os.Exit(0)
	case "failed":
		os.Exit(1)
	}
	tmp := t.TempDir()
	for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(key, tmp)
	}
	for _, tc := range []struct {
		mode       string
		cpp        bool
		kind, name string
	}{
		{"valid", false, job.PreC, "unit.i"}, {"valid", true, job.PreCPP, "unit.ii"},
		{"large", false, job.PreC, "unit.i"}, {"large", true, job.PreCPP, "unit.ii"},
		{"oversized", true, "", ""}, {"failed", false, "", ""}, {"late-failure", true, "", ""},
	} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestPreprocess$")
		cmd.Env = append(os.Environ(), "CHICKEN_TEST_PREPROCESS="+tc.mode)
		flags := []string{"-O2", "-ffunction-sections"}
		j, ok, err := Preprocess(context.Background(), cmd, tc.cpp, flags)
		if (err != nil) != (tc.mode == "failed" || tc.mode == "late-failure") || ok != (tc.mode == "valid" || tc.mode == "large") {
			t.Fatal(tc.mode, err, ok)
		}
		if ok && (j.Kind != tc.kind || j.Input.Name != tc.name || !slices.Equal(j.Flags, flags) || j.Validate(false) != nil) {
			t.Fatal(j)
		}
		if tc.mode == "large" {
			if !j.Streamed() || j.Size() != job.MaxInput+100 || j.CopySource(io.Discard) != nil {
				t.Fatal("invalid large unit")
			}
		} else if ok && string(j.Input.Data) != "int value = 42;" {
			t.Fatal("small unit changed")
		}
		j.Close()
		if files, err := os.ReadDir(tmp); err != nil || len(files) != 0 {
			t.Fatal("staging files leaked", files, err)
		}
	}
	for _, arg := range []string{"-I/private", "-DBASE=5", "-Xclang", "@file", "-o", "-ivfsoverlay", "--target=arbitrary"} {
		if _, ok, err := Preprocess(context.Background(), exec.Command("must-not-run"), false, []string{arg}); ok || err != nil {
			t.Fatalf("unapproved argument %s reached preprocessing", arg)
		}
	}
}

func TestStagingSlots(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(key, dir)
	}
	prepare := func() (Prepared, bool) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestPreprocess$")
		cmd.Env = append(os.Environ(), "CHICKEN_TEST_PREPROCESS=large")
		p, ok, err := Preprocess(context.Background(), cmd, true, nil)
		if err != nil {
			t.Fatal(err)
		}
		return p, ok
	}
	a, ok := prepare()
	defer a.Close()
	if !ok || !a.Streamed() {
		t.Fatal("missing first staging slot")
	}
	b, ok := prepare()
	defer b.Close()
	if !ok || !b.Streamed() {
		t.Fatal("missing second staging slot")
	}
	if _, ok := prepare(); ok {
		t.Fatal("exceeded staging slots")
	}
	a.Close()
	c, ok := prepare()
	defer c.Close()
	if !ok || !c.Streamed() || c.CopySource(io.Discard) != nil {
		t.Fatal("failed to reuse released slot")
	}
	if b.CopySource(io.Discard) != nil {
		t.Fatal("changed another staging slot")
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestFilterCannotSelectLocalLane(t *testing.T) {
	j := job.Job{Kind: "nul-filter-v1:tool:" + strings.Repeat("a", 64),
		Input: job.File{Name: "stdin", Data: []byte("input")}}
	calls := 0
	c := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "POST" || r.URL.String() != "http://chicken/filter" {
			t.Fatal(r.URL)
		}
		return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
	})}
	if _, err := compile(context.Background(), c, j); err == nil || calls != 1 {
		t.Fatal("filter accepted a local fallback or retried")
	}
}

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

// Exercise the real relay and scheduler with two independent worker lanes.
// The burst exceeds the number of open relay connections. The first unit
// on each lane waits for the other to prove both are in flight.
func TestConcurrentNativeRequests(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var ready atomic.Int32
	both := make(chan struct{})
	lane := func(name string) build.Worker {
		var once sync.Once
		return build.Worker{Name: name, Run: func(ctx context.Context, j job.Job) job.Result {
			once.Do(func() {
				if ready.Add(1) == 2 {
					close(both)
				}
			})
			select {
			case <-both:
			case <-ctx.Done():
				return job.Result{Error: ctx.Err().Error()}
			}
			if len(j.Files) != 0 || j.Project != nil || j.Kind != job.PreC && j.Kind != job.PreCPP {
				return job.Result{Error: "unexpected input"}
			}
			return job.Result{Data: append([]byte("object:"), j.Input.Data...), Credits: 3}
		}}
	}
	var log bytes.Buffer
	run, report := build.Dispatch([]build.Worker{lane("one"), lane("two")}, &log)
	stop := remote.ServeRelay(ctx, l, 2, run, nil, nil)
	defer stop()
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp4", l.Addr().String())
	}}}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			j := job.Job{Kind: job.PreC, Input: job.File{Name: "unit.i", Data: []byte{byte('a' + i)}}}
			if i%2 == 1 {
				j.Kind, j.Input.Name = job.PreCPP, "unit.ii"
			}
			got, err := compile(ctx, c, j)
			if err != nil || string(got) != "object:"+string(j.Input.Data) {
				t.Errorf("unit %d: %s %v", i, got, err)
			}
		}()
	}
	wg.Wait()
	report()
	if !strings.Contains(log.String(), "remote  8 operations  24 credits") {
		t.Error(log.String())
	}
}

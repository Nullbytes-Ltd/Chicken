package deps

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSources(t *testing.T) {
	for _, raw := range []string{"https://index.crates.io/3/s/syn", "https://index.crates.io/it/oa/itoa", "https://static.crates.io/crates/itoa/itoa-1.0.15.crate", "https://codeload.github.com/fmtlib/fmt/tar.gz/refs/tags/11.1.4", "https://gitlab.com/group/name/-/archive/v1/source.tar.gz"} {
		if !allowed(raw) {
			t.Error(raw)
		}
	}
	for _, raw := range []string{"file:///etc/passwd", "http://index.crates.io/3/s/syn", "https://index.crates.io@localhost/3/s/syn", "https://127.0.0.1/", "https://index.crates.io.example.org/3/s/syn", "https://index.crates.io:443/3/s/syn", "https://codeload.github.com/org/repo/tar.gz/../../api", "https://static.crates.io/crates/a/b.crate?key=token"} {
		if allowed(raw) {
			t.Error(raw)
		}
	}
}

func TestLifecycle(t *testing.T) {
	dir := t.TempDir()
	n := 0
	get := func(offline, refresh bool, code int, want string) {
		t.Helper()
		c, err := Open(dir, offline, refresh)
		if err != nil {
			t.Fatal(err)
		}
		c.client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			if offline {
				t.Fatal("offline made network request")
			}
			n++
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(fmt.Sprint(n)))}, nil
		})
		req := httptest.NewRequest("GET", "/deps", nil)
		req.Header.Set("Chicken-URL", "https://index.crates.io/it/oa/itoa")
		w := httptest.NewRecorder()
		c.ServeHTTP(w, req)
		if w.Code != code || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%d: %s", w.Code, w.Body.String())
		}
	}
	get(true, false, 503, "offline cache miss")
	get(false, false, 200, "1")
	get(true, false, 200, "1")
	get(false, false, 200, "1")
	get(false, true, 200, "2")
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	if err = os.WriteFile(filepath.Join(dir, files[0].Name()), make([]byte, 42), 0600); err != nil {
		t.Fatal(err)
	}
	get(true, false, 503, "offline cache miss")
	get(false, false, 200, "3")
	if _, err = Open(dir, true, true); err == nil {
		t.Error("conflicting flags accepted")
	}
}

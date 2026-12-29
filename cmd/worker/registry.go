package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/deps"
)

// Cargo understands sparse HTTP registries. Bind only inside this container's
// private network namespace, and stop serving before running any build scripts.
func fetchCargo() ([]string, error) {
	var flags []string
	if _, err := os.Stat("Cargo.lock"); err == nil {
		flags = append(flags, "--locked")
	}
	probe := tool("cargo", append([]string{"fetch", "--offline"}, flags...)...)
	probe.Stderr = io.Discard
	if os.Getenv("CHICKEN_PIPE") != "" {
		probe.Stderr = os.Stderr
	}
	if probe.Run() == nil {
		return flags, nil
	} // Path dependencies or vendored sources.

	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	base := "http://" + l.Addr().String()
	srv := http.Server{Handler: registry(base), ReadHeaderTimeout: 5 * time.Second}
	defer srv.Close()
	go srv.Serve(l)
	flags = append(flags, "--config", `source.crates-io.replace-with="chicken"`,
		"--config", `source.chicken.registry="sparse+`+base+`/"`)
	fetch := tool("cargo", append([]string{"fetch"}, flags...)...)
	fetch.Env = append(fetch.Env, "CARGO_NET_OFFLINE=false", "CARGO_NET_RETRY=0")
	if err = fetch.Run(); err != nil {
		return nil, fmt.Errorf("cargo fetch: %w", err)
	}
	return flags, nil
}

type registry string

func (base registry) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		http.NotFound(w, r)
		return
	}
	if r.URL.Path == "/config.json" {
		fmt.Fprintf(w, `{"dl":"%s/crates/{crate}/{version}/download"}`, base)
		return
	}
	raw := "https://index.crates.io" + r.URL.Path
	parts := strings.Split(r.URL.Path, "/")
	if len(parts) == 5 && parts[1] == "crates" && parts[4] == "download" {
		raw = fmt.Sprintf("https://static.crates.io/crates/%s/%s-%s.crate", parts[2], parts[2], parts[3])
	}
	resp, err := deps.Request(r.Context(), raw)
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	defer resp.Body.Close()
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

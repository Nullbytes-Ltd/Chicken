//go:build darwin || windows

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Nullbytes-Ltd/Chicken/internal/deps"
)

// App Sandbox and Windows LPAC block a TCP loopback registry. Ask Cargo to resolve
// against a fresh local-registry directory. Only fetch a missing crate or
// index entry named by Cargo, and let Cargo check versions and checksums.
var missingIndex = regexp.MustCompile("no matching package named `([a-zA-Z0-9_-]+)` found")
var missingCrate = regexp.MustCompile(`([a-zA-Z0-9_-]+)-([0-9]+\.[0-9]+\.[0-9]+[a-zA-Z0-9_+.-]*)\.crate`)

func localRegistry(flags []string) ([]string, error) {
	dir := filepath.Join(scratchDir(), "registry")
	if err := os.MkdirAll(filepath.Join(dir, "index"), 0700); err != nil {
		return nil, err
	}
	flags = append(flags, "--config", `source.crates-io.replace-with="chicken"`,
		"--config", `source.chicken.local-registry="`+filepath.ToSlash(dir)+`"`)
	for tries := 0; tries < 1024; tries++ {
		cmd := tool("cargo", append([]string{"fetch", "--offline"}, flags...)...)
		cmd.Stdout = nil
		cmd.Stderr = nil
		raw, err := cmd.CombinedOutput()
		if err == nil {
			return flags, nil
		}
		var url, out string
		if m := missingIndex.FindSubmatch(raw); m != nil {
			key := indexPath(strings.ToLower(string(m[1])))
			url = "https://index.crates.io/" + key
			out = filepath.Join(dir, "index", key)
		} else if m := missingCrate.FindSubmatch(raw); m != nil {
			url = "https://static.crates.io/crates/" + string(m[1]) + "/" + string(m[0])
			out = filepath.Join(dir, string(m[0]))
		} else {
			return nil, fmt.Errorf("offline resolution: %s", raw)
		}
		if err = os.MkdirAll(filepath.Dir(out), 0700); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if err != nil {
			return nil, fmt.Errorf("resolve %s: %w (%s)", url, err, raw)
		}
		err = deps.Download(context.Background(), url, f)
		closeErr := f.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
	}
	return nil, fmt.Errorf("dependency request budget exhausted")
}

func indexPath(name string) string {
	switch len(name) {
	case 1:
		return "1/" + name
	case 2:
		return "2/" + name
	case 3:
		return "3/" + name[:1] + "/" + name
	default:
		return name[:2] + "/" + name[2:4] + "/" + name
	}
}

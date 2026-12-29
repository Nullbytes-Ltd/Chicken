package main

import (
	"strings"
	"testing"
)

func TestOutputSelection(t *testing.T) {
	items := []artifact{{name: "math", path: "libmath.a"}, {name: "demo", path: "bin/renamed", binary: true},
		{name: "dependency-example", path: "_deps/example", binary: true, dependency: true}}
	a, err := selectArtifact(items, "")
	if err != nil || a.path != "bin/renamed" {
		t.Fatal(a, err)
	}
	a, err = selectArtifact(items, "math")
	if err != nil || a.path != "libmath.a" {
		t.Fatal(a, err)
	}
	if _, err = selectArtifact(items, "missing"); err == nil {
		t.Fatal("unknown target")
	}
	items = append(items, artifact{name: "tool", binary: true})
	if _, err = selectArtifact(items, ""); err == nil || !strings.Contains(err.Error(), "demo, tool") {
		t.Fatal(err)
	}
}

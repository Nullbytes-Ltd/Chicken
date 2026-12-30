package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFilterTemplateAndPaths(t *testing.T) {
	template := []string{"--mode=table", "{input}", "-o", "{output}"}
	in, out, err := matchFilterArgs(template, []string{"--mode=table", "in file", "-o", "out file"})
	if err != nil || in != "in file" || out != "out file" {
		t.Fatal(in, out, err)
	}
	for _, args := range [][]string{nil, {"--mode=other", "in", "-o", "out"}, {"--mode=table", "in", "-o", "out", "extra"}, {"--mode=table", "in", "@arg", "out"}, {"--mode=table", "", "-o", "out"}} {
		if _, _, err := matchFilterArgs(template, args); err == nil {
			t.Fatal("accepted bad arguments", args)
		}
	}
	root := t.TempDir()
	c := batchCopies{root: root}
	defer c.close()
	for _, bad := range []string{`..\escape`, `\\.\NUL`, `\\?\C:\temp\x`, `\\server\file`, "NUL", "file:stream", "output.", filepath.Dir(root), filepath.Join(root, "nul.txt"), `C:relative`} {
		if _, err := c.filterPath(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	p := filepath.Join(root, "file name")
	if err := os.WriteFile(p, []byte("input"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := c.filterPath(p); err != nil || got != p {
		t.Fatal(got, err)
	}
}

func TestFilterStagingSlots(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 2; i++ {
		f, err := stageFilter(root)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
	}
	if _, err := stageFilter(root); err == nil {
		t.Fatal("unbounded stdin staging")
	}
}

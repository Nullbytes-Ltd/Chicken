package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFilterSetRollback(t *testing.T) {
	dir := t.TempDir()
	paths := []string{filepath.Join(dir, "one"), filepath.Join(dir, "two"), filepath.Join(dir, "new")}
	var targets []filterTarget
	var results [][]byte
	for i, path := range paths {
		if i != 2 {
			if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		info, err := filterInfo(path)
		if err != nil {
			t.Fatal(err)
		}
		targets = append(targets, filterTarget{path: path, original: info})
		results = append(results, []byte("replacement"))
	}
	// A late destination conflict forces rollback after both replacements.
	if err := os.WriteFile(paths[2], []byte("concurrent"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishFilterSet(targets, results); err == nil {
		t.Fatal("overwrote a concurrent file")
	}
	check := func(expected []string) {
		t.Helper()
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != len(paths) {
			t.Fatal("staging files left behind", entries, err)
		}
		for i, name := range paths {
			if b, err := os.ReadFile(name); err != nil || string(b) != expected[i] {
				t.Fatal(i, string(b), err)
			}
		}
	}
	check([]string{"original", "original", "concurrent"})
	if err := os.Remove(paths[2]); err != nil {
		t.Fatal(err)
	}
	if err := publishFilterSet(targets, results); err != nil {
		t.Fatal(err)
	}
	check([]string{"replacement", "replacement", "replacement"})
}

func TestFilterSetPaths(t *testing.T) {
	root := t.TempDir()
	c := batchCopies{root: root}
	defer c.close()
	args := []string{"--pair"}
	for _, name := range []string{"a", "b", "c", "d"} {
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		args = append(args, p)
	}
	template := []string{"--pair", "{input:2}", "{output:1}", "{input:1}", "{output:2}"}
	in, out, err := c.filterSetPaths(template, args)
	if err != nil || len(in) != 2 || len(out) != 2 || in[0] != args[3] || out[1].path != args[4] {
		t.Fatal(in, out, err)
	}
	for _, change := range []func([]string){
		func(a []string) { a[0] = "--other" },
		func(a []string) { a[2] = a[1] },
		func(a []string) { a[3] = a[1] },
		func(a []string) { a[4] = a[2] },
		func(a []string) { a[2] = filepath.Join(root, "D") },
		func(a []string) { a[3] = filepath.Join(root, "missing") },
		func(a []string) { a[4] = filepath.Join(root, "nul.bin") },
	} {
		bad := append([]string(nil), args...)
		change(bad)
		if _, _, err := c.filterSetPaths(template, bad); err == nil {
			t.Fatal("accepted unsafe set", bad)
		}
	}
}

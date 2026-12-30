package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testCopies(t *testing.T) *batchCopies {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "Chicken.Runner."+strings.Repeat("a", 32))
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	c := &batchCopies{root: dir, pipe: pipe, sdk: `X:\`, remaining: 1024, names: make(map[string]string)}
	t.Cleanup(c.close)
	return c
}

func TestGeneratedCopies(t *testing.T) {
	c := testCopies(t)
	path := filepath.Join(c.root, "script file.cmd")
	const body = "@echo ignored >nul\r\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`cmd /c "` + path + `"`, `cmd /C "` + path + `" "arg two"`, `cmd /s /d /c ""` + path + `" arg"`, `cmd /c call "` + path + `" arg`} {
		got, err := c.command(raw)
		if err != nil || len(c.files) != 1 || got != strings.Replace(raw, path, c.files[0], 1) {
			t.Fatalf("%q -> %q, %v", raw, got, err)
		}
	}
	script, err := os.ReadFile(c.files[0])
	if err != nil || string(script) != "@echo ignored >"+pipe+"\r\n" {
		t.Fatal(string(script), err)
	}
	copyPath := c.files[0]
	c.close()
	if _, err := os.Stat(copyPath); !os.IsNotExist(err) {
		t.Fatal("copy left behind")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != body {
		t.Fatal("generator file changed")
	}
}

func TestGeneratedBoundaries(t *testing.T) {
	c := testCopies(t)
	other := filepath.Join(filepath.Dir(c.root), "elsewhere.bat")
	if err := os.WriteFile(other, []byte("echo x >nul"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{other, `\\server\share\x.cmd`, `\\.\NUL`, `%NAME%.cmd`, `!NAME!.bat`, `dir\file:alt.cmd`} {
		if out, err := c.stage(s, "", 0); out != "" || err != nil {
			t.Fatalf("unexpected adaptation %q -> %q %v", s, out, err)
		}
	}
	t.Run("hardlink", func(t *testing.T) {
		link := filepath.Join(c.root, "linked.bat")
		if err := os.Link(other, link); err != nil {
			if os.IsPermission(err) {
				t.Skip("test account cannot create hard links")
			}
			t.Fatal(err)
		}
		if _, err := c.stage(link, "", 0); err == nil {
			t.Fatal("accepted hard link")
		}
	})
	c.remaining = 2
	path := filepath.Join(c.root, "large.bat")
	if err := os.WriteFile(path, []byte("echo ignore >NUL"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.stage(path, "", 0); err == nil {
		t.Fatal("accepted oversized input")
	}
	if len(c.files) != 0 {
		t.Fatal("unexpected staging")
	}
}

func TestPrepareRejectsNonScripts(t *testing.T) {
	c := testCopies(t)
	outside := filepath.Join(filepath.Dir(c.root), "elsewhere.cmd")
	if err := os.WriteFile(outside, []byte("echo x >NUL"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {outside}, {filepath.Join(c.root, "missing.cmd")}, {filepath.Join(c.root, "x.exe")}, {"a", "b"}} {
		if c.prepare(args) == nil {
			t.Fatalf("accepted %q", args)
		}
	}
	if len(c.files) != 0 {
		t.Fatal("unexpected output files")
	}
}

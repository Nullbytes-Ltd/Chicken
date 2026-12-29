package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRejectUnpinnedCargo(t *testing.T) {
	bin, work := t.TempDir(), t.TempDir()
	path := filepath.Join(bin, "cargo.exe")
	if err := os.WriteFile(path, []byte("different Cargo"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := stage(bin, work); err == nil {
		t.Fatal("packaged an unknown Cargo executable")
	}
	for _, out := range []string{filepath.Join(bin, "chicken-cargo.exe"), filepath.Join(work, "cargo.def")} {
		if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected output %s: %v", out, err)
		}
	}
}

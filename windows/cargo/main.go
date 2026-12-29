// Package the pinned unsigned Windows GNU Cargo with Chicken's private
// child stdio library. Leave the vendor tool and archive intact. This is
// SDK construction only, never run in a project or on an input artifact.
package main

import (
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const cargoSHA = "32864325c470d231d7e7d4d4e9ccceab7446c1b84148c8d332a837aac4e55192"

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: go run ./windows/cargo SDK-BIN WORK-DIR")
	}
	if err := stage(os.Args[1], os.Args[2]); err != nil {
		log.Fatal(err)
	}
}

func stage(bin, work string) error {
	data, err := os.ReadFile(filepath.Join(bin, "cargo.exe"))
	if err != nil {
		return err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != cargoSHA {
		return fmt.Errorf("unsupported Cargo, expected pinned 1.101.0 x86_64-pc-windows-gnu")
	}
	exe, err := pe.NewFile(bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer exe.Close()
	syms, err := exe.ImportedSymbols()
	if err != nil {
		return err
	}
	// Only the descriptor containing Rust std's CreateFileW changes.
	// The three other kernel32 imports keep their original bindings.
	forward := map[string]bool{}
	for _, s := range syms {
		name, lib, _ := strings.Cut(s, ":")
		if strings.EqualFold(lib, "kernel32.dll") {
			forward[name] = true
		}
	}
	if !forward["CreateFileA"] || !forward["CreateFileW"] || !forward["GetFinalPathNameByHandleW"] {
		return fmt.Errorf("missing Cargo I/O import")
	}
	delete(forward, "CreateFileA")
	delete(forward, "CreateFileW")
	delete(forward, "GetFinalPathNameByHandleW")
	var lines []string
	for name := range forward {
		lines = append(lines, name+"=KERNEL32."+name)
	}
	sort.Strings(lines)
	def := "LIBRARY chick-io.dll\nEXPORTS\nCreateFileA=chicken_open_a\nCreateFileW=chicken_open\nGetFinalPathNameByHandleW=chicken_path\n" + strings.Join(lines, "\n") + "\n"
	if err = os.WriteFile(filepath.Join(work, "cargo.def"), []byte(def), 0600); err != nil {
		return err
	}
	const offset = 0x22e2904 // cargoSHA, kernel32.dll descriptor for std
	if string(data[offset:offset+13]) != "kernel32.dll\x00" {
		return fmt.Errorf("unexpected Cargo layout")
	}
	copy(data[offset:], "chick-io.dll")
	return os.WriteFile(filepath.Join(bin, "chicken-cargo.exe"), data, 0700)
}

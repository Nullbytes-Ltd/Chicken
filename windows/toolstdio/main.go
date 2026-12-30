// Build an optional Chicken SDK tool from the owner's pinned, unsigned
// standalone EXE. This installer never runs the tool or edits its source.
// Only the fixed SDK stream adapter is supported.
package main

import (
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	provider    = "ck-stdio.dll"
	maxToolSize = 256 << 20
)

var toolName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_+-]{0,62}$`)
var unsupported = errors.New("need an unsigned, unbound native x64 EXE with direct named KERNEL32 CreateFileA/W imports")

func main() {
	if len(os.Args) != 4 || !toolName.MatchString(os.Args[1]) || os.Getenv("APPDATA") == "" {
		log.Fatal("use scripts/windows-tool.ps1 -DirectNul")
	}
	sdk := filepath.Join(os.Getenv("APPDATA"), "chicken", "toolchains", "native")
	if err := install(sdk, os.Args[1], os.Args[2], os.Args[3]); err != nil {
		log.Fatal(err)
	}
}

func install(sdk, name, pin, source string) error {
	dir := filepath.Join(sdk, "tools", "programs", name+".exe")
	st, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() > maxToolSize {
		return errors.New("need a regular executable no larger than 256 MiB")
	}
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	if !strings.EqualFold(fmt.Sprintf("%x", sha256.Sum256(data)), pin) {
		return errors.New("tool checksum mismatch")
	}
	list, err := os.ReadFile(filepath.Join(sdk, "shell", "stdio-exports.txt"))
	if err != nil {
		return err
	}
	exports := make(map[string]bool)
	for _, s := range strings.Fields(string(list)) {
		exports[s] = true
	}
	if err := prepare(data, exports); err != nil {
		return err
	}
	// No partial registration or SDK image change on rejected input.
	if err = os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return err
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	out, err := os.OpenFile(filepath.Join(dir, name+".exe"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	if _, err = out.Write(data); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// Accept only file-backed, non-executable import metadata. Restrict every
// operation to the section as well as the actual file, without RVA wrapping.
func importData(f *pe.File, data []byte, rva uint32) []byte {
	for _, s := range f.Sections {
		if (s.Name != ".rdata" && s.Name != ".idata") || s.Characteristics&pe.IMAGE_SCN_MEM_EXECUTE != 0 || rva < s.VirtualAddress {
			continue
		}
		offset := uint64(rva - s.VirtualAddress)
		length := uint64(min(s.Size, s.VirtualSize))
		end := uint64(s.Offset) + length
		if offset < length && end <= uint64(len(data)) {
			return data[uint64(s.Offset)+offset : end]
		}
	}
	return nil
}

// Validate every named import sharing the descriptor against the pinned
// SDK's export list, including any calls unrelated to file I/O.
func directOpens(f *pe.File, data, desc []byte, exports map[string]bool) (bool, error) {
	u32 := binary.LittleEndian.Uint32
	names := importData(f, data, u32(desc))
	addresses := importData(f, data, u32(desc[16:]))
	if u32(desc[4:]) != 0 {
		return false, unsupported
	}
	direct := false
	for len(names) >= 8 && len(addresses) >= 8 {
		if !bytes.Equal(names[:8], addresses[:8]) {
			return false, unsupported
		}
		rva := binary.LittleEndian.Uint64(names)
		if rva == 0 {
			return direct, nil
		}
		if rva > 0xffffffff {
			return false, unsupported
		}
		entry := importData(f, data, uint32(rva))
		if len(entry) < 3 {
			return false, unsupported
		}
		name, _, ok := bytes.Cut(entry[2:min(len(entry), 260)], []byte{0})
		if !ok || !exports[string(name)] {
			return false, unsupported
		}
		if string(name) == "CreateFileA" || string(name) == "CreateFileW" {
			direct = true
		}
		names, addresses = names[8:], addresses[8:]
	}
	return false, unsupported
}

func validateImage(f *pe.File) error {
	header, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	if !ok || f.Machine != pe.IMAGE_FILE_MACHINE_AMD64 ||
		f.Characteristics&(pe.IMAGE_FILE_EXECUTABLE_IMAGE|pe.IMAGE_FILE_DLL) != pe.IMAGE_FILE_EXECUTABLE_IMAGE ||
		header.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_CUI && header.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI ||
		header.NumberOfRvaAndSizes != 16 || header.DllCharacteristics&pe.IMAGE_DLLCHARACTERISTICS_FORCE_INTEGRITY != 0 {
		return unsupported
	}
	for _, i := range []int{pe.IMAGE_DIRECTORY_ENTRY_SECURITY, pe.IMAGE_DIRECTORY_ENTRY_BOUND_IMPORT, pe.IMAGE_DIRECTORY_ENTRY_DELAY_IMPORT, pe.IMAGE_DIRECTORY_ENTRY_COM_DESCRIPTOR} {
		if header.DataDirectory[i] != (pe.DataDirectory{}) {
			return unsupported
		}
	}
	// A name in one section must never also point into another section
	// or the headers, even on an invalid image with overlapping file ranges.
	if len(f.Sections) > 96 {
		return unsupported
	}
	for i, s := range f.Sections {
		if s.Size == 0 {
			continue
		}
		if s.Offset < header.SizeOfHeaders {
			return unsupported
		}
		for _, other := range f.Sections[:i] {
			if other.Size != 0 && uint64(s.Offset) < uint64(other.Offset)+uint64(other.Size) && uint64(other.Offset) < uint64(s.Offset)+uint64(s.Size) {
				return unsupported
			}
		}
	}
	return nil
}

func prepare(data []byte, exports map[string]bool) error {
	f, err := pe.NewFile(bytes.NewReader(data))
	if err != nil {
		return unsupported
	}
	defer f.Close()
	if err := validateImage(f); err != nil {
		return err
	}
	table := f.OptionalHeader.(*pe.OptionalHeader64).DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_IMPORT]
	desc := importData(f, data, table.VirtualAddress)
	if uint64(table.Size) > uint64(len(desc)) || table.Size > 1<<20 {
		return unsupported
	}
	desc = desc[:table.Size]
	var targets [][]byte
	for len(desc) >= 20 {
		if bytes.Equal(desc[:20], make([]byte, 20)) {
			if len(targets) == 0 {
				return unsupported
			}
			// Change only validated import names in the new SDK copy.
			// No code, entry points or ordinary strings are rewritten.
			for _, target := range targets {
				copy(target, provider)
			}
			return nil
		}
		name := importData(f, data, binary.LittleEndian.Uint32(desc[12:]))
		if len(name) == 0 {
			return unsupported
		}
		if len(name) >= 13 && strings.EqualFold(string(name[:13]), "kernel32.dll\x00") {
			direct, err := directOpens(f, data, desc, exports)
			if err != nil {
				return err
			}
			if direct {
				targets = append(targets, name[:12])
			}
		}
		desc = desc[20:]
	}
	return unsupported
}

package main

import (
	"bytes"
	"debug/pe"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOnlyUnsignedNativeTools(t *testing.T) {
	header := &pe.OptionalHeader64{NumberOfRvaAndSizes: 16, Subsystem: pe.IMAGE_SUBSYSTEM_WINDOWS_CUI}
	f := &pe.File{FileHeader: pe.FileHeader{Machine: pe.IMAGE_FILE_MACHINE_AMD64, Characteristics: pe.IMAGE_FILE_EXECUTABLE_IMAGE}, OptionalHeader: header}
	if err := validateImage(f); err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{pe.IMAGE_DIRECTORY_ENTRY_SECURITY, pe.IMAGE_DIRECTORY_ENTRY_BOUND_IMPORT, pe.IMAGE_DIRECTORY_ENTRY_DELAY_IMPORT, pe.IMAGE_DIRECTORY_ENTRY_COM_DESCRIPTOR} {
		header.DataDirectory[i].Size = 1
		if validateImage(f) == nil {
			t.Fatalf("accepted directory %d", i)
		}
		header.DataDirectory[i] = pe.DataDirectory{}
	}
	header.DllCharacteristics = pe.IMAGE_DLLCHARACTERISTICS_FORCE_INTEGRITY
	if validateImage(f) == nil {
		t.Fatal("accepted forced integrity image")
	}
	header.DllCharacteristics = 0
	f.Characteristics |= pe.IMAGE_FILE_DLL
	if validateImage(f) == nil {
		t.Fatal("accepted DLL")
	}
	f.Characteristics = pe.IMAGE_FILE_EXECUTABLE_IMAGE
	f.Machine = pe.IMAGE_FILE_MACHINE_I386
	if validateImage(f) == nil {
		t.Fatal("accepted x86")
	}
}

func TestImportBounds(t *testing.T) {
	section := &pe.Section{SectionHeader: pe.SectionHeader{Name: ".rdata", VirtualAddress: 4096, VirtualSize: 64, Offset: 8, Size: 32}}
	f := &pe.File{Sections: []*pe.Section{section}}
	data := make([]byte, 40)
	if len(importData(f, data, 4096)) != 32 {
		t.Fatal("unexpected file range")
	}
	for _, rva := range []uint32{0, 4095, 4128, 0xffffffff} {
		if importData(f, data, rva) != nil {
			t.Fatal("accepted out-of-range import")
		}
	}
	section.Characteristics = pe.IMAGE_SCN_MEM_EXECUTE
	if importData(f, data, 4096) != nil {
		t.Fatal("accepted executable section")
	}
	section.Characteristics = 0
	section.Offset = 0xfffffff0
	if importData(f, data, 4096) != nil {
		t.Fatal("accepted wrapping file offset")
	}
}

func TestNoOutputForUnknownTool(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "tools", "programs", "test.exe")
	source := filepath.Join(root, "unrecognized.exe")
	original := []byte("not an EXE")
	if err := os.WriteFile(source, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := install(root, "test", strings.Repeat("0", 64), source); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("pin: %v", err)
	}
	if err := prepare(original, nil); err == nil {
		t.Fatal("accepted invalid file")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) || !bytes.Equal(original, []byte("not an EXE")) {
		t.Fatal("changed files after rejection")
	}
}

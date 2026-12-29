package main

import (
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"unsafe"
)

func checkSandbox() error {
	// Windows rewrites the profile variables when creating an AppContainer.
	// Use only the kernel-selected working directory supplied by our broker.
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	for _, name := range []string{"TEMP", "TMP", "LOCALAPPDATA", "APPDATA", "HOME", "USERPROFILE"} {
		if err := os.Setenv(name, dir); err != nil {
			return err
		}
	}
	{
		const kind = 29
		var value, n uint32
		err := windows.GetTokenInformation(windows.GetCurrentProcessToken(), kind, (*byte)(unsafe.Pointer(&value)), 4, &n)
		if err != nil || value != 1 {
			return fmt.Errorf("strict LPAC required (class %d: %v)", kind, err)
		}
	}
	if _, err := os.ReadFile(".ordinary-container"); !os.IsPermission(err) {
		return fmt.Errorf("LPAC read restriction not applied (%v)", err)
	}
	var member uint32
	ok, _, err := windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob").Call(uintptr(windows.CurrentProcess()), 0, uintptr(unsafe.Pointer(&member)))
	if ok == 0 || member != 1 {
		return fmt.Errorf("missing Windows job: %v", err)
	}
	f, err := os.CreateTemp(".", "probe-")
	if err != nil {
		return fmt.Errorf("workspace unavailable: %w", err)
	}
	f.Close()
	// The parent removes the complete directory after all processes exit.
	if f, err = os.CreateTemp(filepath.Join(os.Getenv("CHICKEN_SDK"), "bin"), "probe-"); err == nil {
		f.Close()
		os.Remove(f.Name())
		return fmt.Errorf("toolchain is writable")
	}
	if !os.IsPermission(err) {
		return fmt.Errorf("cannot verify SDK permissions: %w", err)
	}
	probe := len(os.Args) == 2 && os.Args[1] == "--probe"
	if probe || os.Getenv("CHICKEN_PIPE") != "" {
		if err := startNullPipe(); err != nil {
			// A host without private streams can still compile single units.
			if probe {
				return nil
			}
			return fmt.Errorf("private null streams: %w", err)
		}
	}
	return nil
}

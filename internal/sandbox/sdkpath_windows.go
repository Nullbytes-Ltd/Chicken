package sandbox

import (
	"fmt"
	"golang.org/x/sys/windows"
	"unsafe"
)

// LLVM calls GetLongPathName on its executable, which can require read
// access to ancestors outside the SDK. Expose a short read-only path to
// this tree without granting the worker any rights on those ancestors.
func sdkPath(dir string) (string, func(), error) {
	define := windows.NewLazySystemDLL("kernel32.dll").NewProc("DefineDosDeviceW")
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return "", nil, err
	}
	for i := 25; i >= 4; i-- {
		if mask&(1<<i) != 0 {
			continue
		}
		name := string(rune('A'+i)) + ":"
		set := func(flags uintptr) error {
			r, _, err := define.Call(flags|8, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(name))), uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(dir))))
			if r == 0 {
				return err
			}
			return nil
		}
		if err := set(0); err != nil {
			return "", nil, err
		}
		return name + `\`, func() { _ = set(2 | 4) }, nil
	}
	return "", nil, fmt.Errorf("no free SDK drive")
}

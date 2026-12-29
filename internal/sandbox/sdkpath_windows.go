package sandbox

import (
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// LLVM calls GetLongPathName on its executable, which can require read
// access to ancestors outside the SDK. Expose a short read-only path to
// this tree without granting the worker any rights on those ancestors.
func sdkPath(dir string) (string, func(), error) {
	// Serialize drive selection across the agent and local CLI in this
	// session. An abandoned mutex is safe because we rescan the drive mask.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	mu, err := windows.CreateMutex(nil, false, windows.StringToUTF16Ptr(`Local\Chicken.SDK.Map`))
	if err != nil && err != windows.ERROR_ALREADY_EXISTS {
		return "", nil, err
	}
	defer windows.CloseHandle(mu)
	if state, err := windows.WaitForSingleObject(mu, 2000); err != nil || state != windows.WAIT_OBJECT_0 && state != windows.WAIT_ABANDONED {
		return "", nil, fmt.Errorf("SDK drive selection unavailable (%d, %v)", state, err)
	}
	defer windows.ReleaseMutex(mu)
	expected, err := os.Stat(dir)
	if err != nil {
		return "", nil, err
	}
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
		root := name + `\`
		cleanup := func() {
			if err := set(2 | 4); err != nil {
				fmt.Fprintf(os.Stderr, "Chicken: cannot release %s (%v)\n", name, err)
			}
		}
		if got, e := os.Stat(root); e != nil || !os.SameFile(expected, got) {
			cleanup()
			return "", nil, fmt.Errorf("unexpected SDK drive target (%v)", e)
		}
		return root, cleanup, nil
	}
	return "", nil, fmt.Errorf("no free SDK drive")
}

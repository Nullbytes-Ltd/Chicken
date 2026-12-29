package pool

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

var errLocked = windows.ERROR_LOCK_VIOLATION

func (p *Pool) lock(name string, nonblock bool) (func(), error) {
	f, err := os.OpenFile(filepath.Join(p.Dir, name), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK)
	if nonblock {
		flags |= windows.LOCKFILE_FAIL_IMMEDIATELY
	}
	var offset windows.Overlapped
	h := windows.Handle(f.Fd())
	if err = windows.LockFileEx(h, flags, 0, 1, 0, &offset); err != nil {
		f.Close()
		return nil, err
	}
	return func() { windows.UnlockFileEx(h, 0, 1, 0, &offset); f.Close() }, nil
}

func replaceLedger(from, to string) error {
	a, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	b, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(a, b, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

// MoveFileEx above requests a write-through rename on the local volume.
func syncLedgerDir(string) error { return nil }

var kernel = windows.NewLazySystemDLL("kernel32.dll")
var times = kernel.NewProc("GetSystemTimes")
var memStatus = kernel.NewProc("GlobalMemoryStatusEx")

func readSample() (sample, error) {
	// GetSystemTimes covers only one processor group on very large hosts.
	if windows.GetActiveProcessorCount(0xffff) > 64 {
		return sample{}, errors.New("pressure monitoring requires a single CPU group")
	}
	var idle, k, user int64
	if ok, _, err := times.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&user))); ok == 0 {
		return sample{}, fmt.Errorf("GetSystemTimes: %w", err)
	}
	var mem struct {
		Length, Load     uint32
		Total, Available uint64
		Other            [5]uint64
	}
	mem.Length = uint32(unsafe.Sizeof(mem))
	if ok, _, err := memStatus.Call(uintptr(unsafe.Pointer(&mem))); ok == 0 {
		return sample{}, fmt.Errorf("GlobalMemoryStatusEx: %w", err)
	}
	// Windows kernel time already includes idle ticks.
	return sample{idle: idle, total: k + user, available: int64(mem.Available >> 10)}, nil
}

package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel    = windows.NewLazySystemDLL("kernel32.dll")
	times     = kernel.NewProc("GetSystemTimes")
	memStatus = kernel.NewProc("GlobalMemoryStatusEx")
)

// Use the same Windows counters as internal/pool/host_windows.go.
func readCounters() (counters, error) {
	var idle, kernelTime, user uint64
	ok, _, err := times.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernelTime)), uintptr(unsafe.Pointer(&user)))
	if ok == 0 {
		return counters{}, err
	}
	var mem struct {
		Length, Load     uint32
		Total, Available uint64
		Other            [5]uint64
	}
	mem.Length = uint32(unsafe.Sizeof(mem))
	if ok, _, err = memStatus.Call(uintptr(unsafe.Pointer(&mem))); ok == 0 {
		return counters{}, err
	}
	return counters{idle, kernelTime + user, mem.Available >> 20}, nil
}

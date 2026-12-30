package sandbox

import (
	"fmt"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
	"golang.org/x/sys/windows"
	"unsafe"
)

type rateInfo struct{ Flags, Rate uint32 }

func newJob(p pool.Policy, filter bool) (windows.Handle, error) {
	if err := p.Validate(); err != nil {
		return 0, err
	}
	cpu, mem := p.PerSlot()
	count := int(windows.GetActiveProcessorCount(0xffff))
	if count == 0 || count > 64 {
		return 0, fmt.Errorf("strict mode needs a single processor group")
	}
	// Job CPU rate is in hundredths of one percent of total CPU cycles.
	const rateEnable, rateHardCap = 1, 4
	rate := rateInfo{Flags: rateEnable | rateHardCap, Rate: uint32(min(10000, cpu*10/count))}
	if rate.Rate == 0 {
		return 0, fmt.Errorf("CPU limit too small for this host")
	}
	var lim windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	lim.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_JOB_MEMORY | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS | windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_PRIORITY_CLASS
	lim.BasicLimitInformation.ActiveProcessLimit = 64
	if filter {
		// The guarded worker and exactly one standalone child.
		lim.BasicLimitInformation.ActiveProcessLimit = 2
	}
	lim.BasicLimitInformation.PriorityClass = windows.IDLE_PRIORITY_CLASS
	lim.JobMemoryLimit = uintptr(mem) << 20
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	success := false
	defer func() {
		if !success {
			windows.CloseHandle(h)
		}
	}()
	if _, err = windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&lim)), uint32(unsafe.Sizeof(lim))); err != nil {
		return 0, fmt.Errorf("set job limits: %w", err)
	}
	if _, err = windows.SetInformationJobObject(h, windows.JobObjectCpuRateControlInformation, uintptr(unsafe.Pointer(&rate)), uint32(unsafe.Sizeof(rate))); err != nil {
		return 0, fmt.Errorf("set job CPU cap: %w", err)
	}
	var actual windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	var cpuInfo rateInfo
	if err = windows.QueryInformationJobObject(h, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&actual)), uint32(unsafe.Sizeof(actual)), nil); err != nil {
		return 0, err
	}
	if err = windows.QueryInformationJobObject(h, windows.JobObjectCpuRateControlInformation, uintptr(unsafe.Pointer(&cpuInfo)), uint32(unsafe.Sizeof(cpuInfo)), nil); err != nil {
		return 0, err
	}
	if actual.BasicLimitInformation.LimitFlags != lim.BasicLimitInformation.LimitFlags ||
		actual.BasicLimitInformation.ActiveProcessLimit != lim.BasicLimitInformation.ActiveProcessLimit ||
		actual.JobMemoryLimit != lim.JobMemoryLimit || cpuInfo != rate {
		return 0, fmt.Errorf("strict job limits were not applied")
	}
	success = true
	return h, nil
}

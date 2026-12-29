//go:build darwin && cgo

package pool

/*
#include <mach/mach.h>
static int counters(long long *idle, long long *total, long long *available) {
    mach_port_t host = mach_host_self();
    host_cpu_load_info_data_t cpu;
    vm_statistics64_data_t vm;
    vm_size_t size;
    mach_msg_type_number_t n = HOST_CPU_LOAD_INFO_COUNT;
    kern_return_t rc = host_statistics(host, HOST_CPU_LOAD_INFO, (host_info_t)&cpu, &n);
    n = HOST_VM_INFO64_COUNT;
    if (rc == KERN_SUCCESS) rc = host_statistics64(host, HOST_VM_INFO64, (host_info64_t)&vm, &n);
    if (rc == KERN_SUCCESS) rc = host_page_size(host, &size);
    mach_port_deallocate(mach_task_self(), host);
    if (rc != KERN_SUCCESS) return rc;
    *idle = cpu.cpu_ticks[CPU_STATE_IDLE];
    *total = 0;
    for (int i = 0; i < CPU_STATE_MAX; ++i) *total += cpu.cpu_ticks[i];
    *available = ((long long)vm.free_count + vm.inactive_count) * size / 1024;
    return 0;
}
*/
import "C"
import "fmt"

func readSample() (sample, error) {
	var idle, total, avail C.longlong
	if rc := C.counters(&idle, &total, &avail); rc != 0 {
		return sample{}, fmt.Errorf("Mach host statistics: %d", rc)
	}
	return sample{int64(idle), int64(total), int64(avail)}, nil
}

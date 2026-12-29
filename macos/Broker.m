// One short-lived broker per invocation. Only this process resolves the
// application-private service. Compiler processes never run in the broker.
#import <Foundation/Foundation.h>
#include <libproc.h>
#include <mach/mach_time.h>
#include <sys/proc_info.h>
#include <xpc/xpc.h>
#include <unistd.h>

static dispatch_source_t monitor;
static pid_t group;
static uint64_t memory, cpuTime, consumed;
static uint32_t numer, denom;
static struct { pid_t pid; uint64_t ticks; } previous[64];

// Sample the worker's process group outside the sandbox. Never signal a PID
// supplied by a service. Closing the connection cancels the service's own job.
static void sample(void) {
    if (!group) return;
    pid_t pids[65];
    int bytes = proc_listpids(PROC_PGRP_ONLY, group, pids, sizeof(pids));
    if (bytes <= 0) {
        if (errno == ESRCH || !bytes) return; // worker exiting
        perror("sample worker group");
        exit(1);
    }
    int count = bytes / sizeof(pid_t);
    if (count > 64) { fprintf(stderr, "worker process budget exceeded\n"); exit(1); }
    typeof(previous) now = {0};
    uint64_t rss = 0;
    for (int i = 0; i < count; ++i) {
        if (pids[i] <= 0) continue;
        struct proc_taskinfo task = {0};
        if (proc_pidinfo(pids[i], PROC_PIDTASKINFO, 0, &task, sizeof(task)) != sizeof(task)) {
            if (errno == ESRCH || getpgid(pids[i]) != group) continue;
            perror("sample worker task");
            exit(1);
        }
        rss += task.pti_resident_size;
        now[i].pid = pids[i];
        now[i].ticks = task.pti_total_user + task.pti_total_system;
        uint64_t delta = now[i].ticks;
        for (int k = 0; k < 64; ++k)
            if (previous[k].pid == pids[i] && previous[k].ticks <= delta) {
                delta -= previous[k].ticks;
                break;
            }
        consumed += delta;
    }
    memcpy(previous, now, sizeof(now));
    if (rss > memory || consumed * numer / denom > cpuTime) {
        fprintf(stderr, "sampled worker %s budget exceeded\n", rss > memory ? "memory" : "CPU time");
        exit(1);
    }
}

int main(int argc, char **argv) {
    if (argc != 6 || !getuid() || getuid() != geteuid()) return 2;
    @autoreleasepool {
        int seconds = atoi(argv[1]), cpu = atoi(argv[2]), mib = atoi(argv[3]);
        if (seconds < 1 || seconds > 300 || cpu < 100 || cpu > 8000 || mib < 256 || mib > 16384) return 2;
        memory = (uint64_t)mib << 20;
        cpuTime = (uint64_t)seconds * cpu * 1000000;
        mach_timebase_info_data_t tb;
        if (mach_timebase_info(&tb) != KERN_SUCCESS) return 1;
        numer = tb.numer;
        denom = tb.denom;
        dispatch_queue_t q = dispatch_get_main_queue();
        BOOL project = !strcmp(argv[4], "project") || !strcmp(argv[4], "distributed");
        const char *service = project ? "dev.nullbytes.Chicken.Project" : "dev.nullbytes.Chicken.Runner";
        xpc_connection_t peer = xpc_connection_create(service, q);
        xpc_connection_set_event_handler(peer, ^(xpc_object_t event) {
            if (xpc_get_type(event) == XPC_TYPE_DICTIONARY)
                group = (pid_t)xpc_dictionary_get_int64(event, "group");
        });
        xpc_connection_resume(peer);
        xpc_object_t req = xpc_dictionary_create(NULL, NULL, 0);
        xpc_dictionary_set_int64(req, "seconds", seconds);
        xpc_dictionary_set_int64(req, "cpu", cpu);
        xpc_dictionary_set_string(req, "mode", argv[4]);
        xpc_dictionary_set_string(req, "canary", argv[5]);
        xpc_dictionary_set_fd(req, "input", STDIN_FILENO);
        xpc_dictionary_set_fd(req, "output", STDOUT_FILENO);
        xpc_dictionary_set_fd(req, "diagnostics", STDERR_FILENO);
        if (project) xpc_dictionary_set_fd(req, "relay", 3);
        monitor = dispatch_source_create(DISPATCH_SOURCE_TYPE_TIMER, 0, 0, q);
        dispatch_source_set_timer(monitor, DISPATCH_TIME_NOW, 100*NSEC_PER_MSEC, 10*NSEC_PER_MSEC);
        dispatch_source_set_event_handler(monitor, ^{ sample(); });
        dispatch_resume(monitor);
        xpc_connection_send_message_with_reply(peer, req, q, ^(xpc_object_t reply) {
            if (xpc_get_type(reply) != XPC_TYPE_DICTIONARY) {
                fprintf(stderr, "Sandboxed XPC service unavailable: %s\n", xpc_copy_description(reply));
                exit(1);
            }
            const char *error = xpc_dictionary_get_string(reply, "error");
            if (error) fprintf(stderr, "XPC: %s\n", error);
            xpc_connection_cancel(peer);
            exit(xpc_dictionary_get_bool(reply, "success") ? 0 : 1);
        });
    }
    dispatch_main();
}

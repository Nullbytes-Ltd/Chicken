// An application-private XPC service with its own App Sandbox. Every
// connection owns one process group. All state changes run on the main queue.
#import <Foundation/Foundation.h>
#include <spawn.h>
#include <sys/wait.h>
#include <time.h>
#include <xpc/xpc.h>
#include <unistd.h>

static pid_t launch(xpc_object_t req, NSString *dir, int seconds, int cpu, NSString **error) {
    NSString *resources = NSBundle.mainBundle.resourcePath;
    NSString *worker = [NSBundle.mainBundle.executablePath.stringByDeletingLastPathComponent
                          stringByAppendingPathComponent:@"worker"];
    NSDictionary *tools = [NSDictionary dictionaryWithContentsOfFile:
                           [resources stringByAppendingPathComponent:@"Tools.plist"]];
    const char *mode = xpc_dictionary_get_string(req, "mode");
    const char *canary = xpc_dictionary_get_string(req, "canary");
    if (!tools || !mode || !canary || (strcmp(mode,"project") && strcmp(mode,"distributed") && strcmp(mode,"unit") && strcmp(mode,"probe"))) {
        *error = @"invalid request or toolchain";
        return -1;
    }
    BOOL project = !strcmp(mode,"project") || !strcmp(mode,"distributed");
    NSString *expected = project ? @"dev.nullbytes.Chicken.Project" : @"dev.nullbytes.Chicken.Runner";
    if (![NSBundle.mainBundle.bundleIdentifier isEqualToString:expected]) {
        *error = @"operation not available on this XPC service";
        return -1;
    }
    NSMutableArray<NSString *> *env = [NSMutableArray arrayWithArray:@[
        @"LANG=en_US.UTF-8", @"GOMAXPROCS=2", @"CARGO_NET_OFFLINE=true", @"CARGO_INCREMENTAL=0",
        [@"HOME=" stringByAppendingString:dir], [@"TMPDIR=" stringByAppendingString:dir],
        [@"CHICKEN_SCRATCH=" stringByAppendingString:dir], [@"CARGO_HOME=" stringByAppendingFormat:@"%@/cargo",dir],
        [@"CHICKEN_CANARY=" stringByAppendingString:@(canary)],
        [NSString stringWithFormat:@"CHICKEN_CPU_SECONDS=%d",(seconds*cpu+999)/1000]
    ]];
    for (NSString *key in tools) [env addObject:[NSString stringWithFormat:@"%@=%@",key,tools[key]]];
    if (project) {
        [env addObject:[@"CHICKEN_PROVIDER=" stringByAppendingFormat:@"%@/provider.cmake",resources]];
        [env addObject:[@"CHICKEN_LAUNCHER=" stringByAppendingFormat:@"%@/launcher",worker.stringByDeletingLastPathComponent]];
    }
    if (!strcmp(mode,"distributed")) [env addObject:@"CHICKEN_DISTRIBUTE=1"];
    char *vars[40] = {0};
    if (env.count >= 40) { *error = @"invalid tool environment"; return -1; }
    for (NSUInteger i=0; i<env.count; i++) vars[i]=(char *)env[i].UTF8String;
    char *args[] = {(char *)worker.fileSystemRepresentation,project ? "project" : (char *)mode,NULL};
    posix_spawnattr_t attr;
    posix_spawn_file_actions_t actions;
    int rc = posix_spawnattr_init(&attr);
    if (rc) { *error = @(strerror(rc)); return -1; }
    rc = posix_spawn_file_actions_init(&actions);
    if (rc) { posix_spawnattr_destroy(&attr); *error = @(strerror(rc)); return -1; }
    rc = posix_spawnattr_setflags(&attr, POSIX_SPAWN_SETPGROUP | POSIX_SPAWN_CLOEXEC_DEFAULT);
    if (!rc) rc = posix_spawnattr_setpgroup(&attr, 0);
    if (!rc) rc = posix_spawn_file_actions_addchdir_np(&actions, dir.fileSystemRepresentation);
    const char *keys[] = {"input","output","diagnostics","relay"};
    int fds[] = {-1,-1,-1,-1};
    for (int i=0; !rc && i<(project ? 4 : 3); i++) {
        fds[i] = xpc_dictionary_dup_fd(req, keys[i]);
        rc = fds[i] < 0 ? EBADF : posix_spawn_file_actions_adddup2(&actions, fds[i], i);
    }
    pid_t pid = -1;
    if (!rc) rc = posix_spawn(&pid, args[0], &actions, &attr, args, vars);
    for (int i=0;i<4;i++) if (fds[i]>=0) close(fds[i]);
    posix_spawn_file_actions_destroy(&actions);
    posix_spawnattr_destroy(&attr);
    if (rc) { *error = [NSString stringWithFormat:@"spawn worker: %s",strerror(rc)]; return -1; }
    return pid;
}

static void serve(xpc_connection_t peer) {
    dispatch_queue_t queue = dispatch_get_main_queue();
    xpc_connection_set_target_queue(peer,queue);
    __block pid_t pid = -1;
    __block BOOL used = NO;
    xpc_connection_set_event_handler(peer, ^(xpc_object_t req) {
        @autoreleasepool {
            if (xpc_get_type(req) == XPC_TYPE_ERROR) {
                if (pid>0) kill(-pid, SIGKILL);
                return;
            }
            if (used || xpc_get_type(req) != XPC_TYPE_DICTIONARY ||
                xpc_connection_get_euid(peer)!=geteuid() || !geteuid()) {
                xpc_connection_cancel(peer);
                return;
            }
            used=YES;
            xpc_object_t reply = xpc_dictionary_create_reply(req);
            if (!reply) { xpc_connection_cancel(peer); return; }
            int64_t seconds = xpc_dictionary_get_int64(req,"seconds"), cpu = xpc_dictionary_get_int64(req,"cpu");
            if (seconds<1 || seconds>300 || cpu<100 || cpu>8000) { xpc_connection_cancel(peer); return; }
            NSString *dir = [NSTemporaryDirectory() stringByAppendingPathComponent:
                [@"c-" stringByAppendingString:[NSUUID.UUID.UUIDString substringToIndex:16]]];
            NSError *failure = nil;
            NSString *error = nil;
            if (![NSFileManager.defaultManager createDirectoryAtPath:dir withIntermediateDirectories:NO
                    attributes:@{NSFilePosixPermissions:@0700} error:&failure]) {
                error = failure.localizedDescription;
            } else {
                pid = launch(req,dir,(int)seconds,(int)cpu,&error);
            }
            if (pid<=0) {
                xpc_dictionary_set_string(reply,"error",error.UTF8String ?: "cannot start sandbox");
                xpc_connection_send_message(peer,reply);
                if (!failure) [NSFileManager.defaultManager removeItemAtPath:dir error:nil];
                return;
            }
            xpc_object_t started = xpc_dictionary_create(NULL,NULL,0);
            xpc_dictionary_set_int64(started,"group",pid);
            xpc_connection_send_message(peer,started);
            uint64_t deadline = clock_gettime_nsec_np(CLOCK_MONOTONIC) + seconds*NSEC_PER_SEC;
            __block dispatch_source_t timer = dispatch_source_create(DISPATCH_SOURCE_TYPE_TIMER,0,0,queue);
            dispatch_source_set_timer(timer, DISPATCH_TIME_NOW, 40*NSEC_PER_MSEC, 5*NSEC_PER_MSEC);
            dispatch_source_set_event_handler(timer, ^{
                @autoreleasepool {
                    int status = 0;
                    pid_t done = waitpid(pid,&status,WNOHANG);
                    if (done == 0 || (done<0 && errno==EINTR)) {
                        if (clock_gettime_nsec_np(CLOCK_MONOTONIC) >= deadline) {
                            xpc_dictionary_set_string(reply,"error","runner deadline exceeded");
                            kill(-pid,SIGKILL);
                        }
                        return;
                    }
                    if (done>0) kill(-pid,SIGKILL);
                    pid=-1;
                    dispatch_source_cancel(timer);
                    timer=nil;
                    [NSFileManager.defaultManager removeItemAtPath:dir error:nil];
                    xpc_dictionary_set_bool(reply,"success",done>0 && WIFEXITED(status) && WEXITSTATUS(status)==0);
                    xpc_connection_send_message(peer,reply);
                }
            });
            dispatch_resume(timer);
        }
    });
    xpc_connection_resume(peer);
}

int main(void) {
    xpc_main(serve);
}

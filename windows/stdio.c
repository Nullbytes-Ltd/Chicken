// Child stdio for Chicken's Windows Cargo and host build scripts.
// No broker callbacks, inherited host handles or scratch files. A read end
// with no writers gives EOF. Share a bounded discard pipe within the parent.
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <wchar.h>

static INIT_ONCE sink_once = INIT_ONCE_STATIC_INIT;
static HANDLE sink;

static DWORD WINAPI drain(void *reader) {
    char buf[8192];
    DWORD read;
    while (ReadFile(reader, buf, sizeof(buf), &read, NULL)) {}
    CloseHandle(reader);
    return 0;
}

static BOOL CALLBACK start_sink(PINIT_ONCE once, PVOID param, PVOID *ctx) {
    HANDLE reader;
    if (!CreatePipe(&reader, &sink, NULL, 8192))
        return FALSE;
    HANDLE t = CreateThread(NULL, 0, drain, reader, 0, NULL);
    if (!t) {
        DWORD err = GetLastError();
        CloseHandle(reader);
        CloseHandle(sink);
        SetLastError(err);
        return FALSE;
    }
    CloseHandle(t);
    return TRUE;
}

HANDLE WINAPI chicken_open(LPCWSTR path, DWORD access, DWORD share,
                           LPSECURITY_ATTRIBUTES sa, DWORD mode,
                           DWORD flags, HANDLE tmpl) {
    // Match only the pinned Rust standard library's Stdio::null requests.
    if (!path || !sa || !sa->bInheritHandle || mode != OPEN_EXISTING ||
        (access != GENERIC_READ && access != GENERIC_WRITE) ||
        wcscmp(path, L"\\\\.\\NUL") != 0)
        return CreateFileW(path, access, share, sa, mode, flags, tmpl);

    HANDLE result;
    if (access == GENERIC_READ) {
        HANDLE writer;
        if (!CreatePipe(&result, &writer, NULL, 0))
            return INVALID_HANDLE_VALUE;
        CloseHandle(writer);
        if (!SetHandleInformation(result, HANDLE_FLAG_INHERIT, HANDLE_FLAG_INHERIT)) {
            DWORD err = GetLastError();
            CloseHandle(result);
            SetLastError(err);
            return INVALID_HANDLE_VALUE;
        }
    } else {
        if (!InitOnceExecuteOnce(&sink_once, start_sink, NULL, NULL) ||
            !DuplicateHandle(GetCurrentProcess(), sink, GetCurrentProcess(),
                             &result, 0, TRUE, DUPLICATE_SAME_ACCESS))
            return INVALID_HANDLE_VALUE;
    }
    return result;
}

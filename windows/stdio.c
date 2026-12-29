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

// Some LPAC tokens can query a normalized NT path but cannot ask the
// mount manager to format it with a DOS drive letter. Keep Cargo's tar
// containment checks on the final, kernel-resolved name of the SAME handle.
// Only translate names on the local scratch volume, below the job root.
// Never substitute FILE_NAME_OPENED or an input path for a canonical name.
DWORD WINAPI chicken_path(HANDLE h, LPWSTR out, DWORD size, DWORD flags) {
    DWORD n = GetFinalPathNameByHandleW(h, out, size, flags);
    if (n || flags != (FILE_NAME_NORMALIZED | VOLUME_NAME_DOS) ||
        GetLastError() != ERROR_ACCESS_DENIED)
        return n;

    WCHAR root[MAX_PATH], target[MAX_PATH], drive[] = L"?:";
    DWORD count = GetEnvironmentVariableW(L"TEMP", root, MAX_PATH);
    if (count < 4 || count >= MAX_PATH || root[1] != L':' || root[2] != L'\\')
        goto fail;
    drive[0] = root[0];
    if (!QueryDosDeviceW(drive, target, MAX_PATH) ||
        wcsncmp(target, L"\\Device\\HarddiskVolume", 22) != 0)
        goto fail;

    WCHAR path[32768];
    n = GetFinalPathNameByHandleW(h, path, ARRAYSIZE(path),
                                  FILE_NAME_NORMALIZED | VOLUME_NAME_NT);
    size_t volume = wcslen(target);
    if (!n || n >= ARRAYSIZE(path) || n < volume + count - 2 ||
        wcsncmp(path, target, volume) ||
        wcsncmp(path + volume, root + 2, count - 2) ||
        (path[volume + count - 2] && path[volume + count - 2] != L'\\'))
        goto fail;
    DWORD length = 6 + n - (DWORD)volume;
    if (length >= size)
        return length + 1;
    memcpy(out, L"\\\\?\\", 4 * sizeof(WCHAR));
    memcpy(out + 4, drive, 2 * sizeof(WCHAR));
    memcpy(out + 6, path + volume, (n - volume + 1) * sizeof(WCHAR));
    return length;
fail:
    SetLastError(ERROR_ACCESS_DENIED);
    return 0;
}

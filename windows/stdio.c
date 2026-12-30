// Private null streams for the Windows SDK. All opens in one process
// share one bounded pipe. Nothing is opened or drained by the broker.
#define WIN32_LEAN_AND_MEAN
#define _WIN32_WINNT 0x0A00
#define NTDDI_VERSION 0x0A000007
#include <windows.h>
#include <stdio.h>
#include <string.h>
#include <wchar.h>

static INIT_ONCE null_once = INIT_ONCE_STATIC_INIT;
static HANDLE client;

#ifdef CHICKEN_PROJECT_TOOL
// Registered tools reuse one connection to the project worker. Do not
// connect to an arbitrary environment path or fall back to a real device.
static BOOL CALLBACK start_null(PINIT_ONCE once, PVOID param, PVOID *ctx) {
    (void)once;
    (void)param;
    (void)ctx;
    const WCHAR prefix[] = L"\\\\.\\pipe\\LOCAL\\ck-";
    WCHAR name[ARRAYSIZE(prefix) + 32];
    DWORD length = GetEnvironmentVariableW(L"CHICKEN_NUL", name, ARRAYSIZE(name));
    DWORD container = 0, bytes;
    BOOL member = FALSE;
    if (length != ARRAYSIZE(name) - 1 ||
        wcsncmp(name, prefix, ARRAYSIZE(prefix) - 1) ||
        wcsspn(name + ARRAYSIZE(prefix) - 1, L"0123456789abcdef") != 32 ||
        !GetTokenInformation(GetCurrentProcessToken(), TokenIsAppContainer,
                             &container, sizeof(container), &bytes) || !container ||
        !IsProcessInJob(GetCurrentProcess(), NULL, &member) || !member) {
        SetLastError(ERROR_ACCESS_DENIED);
        return FALSE;
    }
    client = CreateFileW(name, GENERIC_READ | GENERIC_WRITE, 0, NULL,
                         OPEN_EXISTING, SECURITY_SQOS_PRESENT | SECURITY_ANONYMOUS, NULL);
    return client != INVALID_HANDLE_VALUE;
}
#else
// Cargo also runs during offline resolution. Its own pipe and two
// threads live in the calling LPAC process.
typedef struct {
    HANDLE pipe;
    OVERLAPPED io;
    BOOL input;
} Pump;

static DWORD WINAPI pump(void *arg) {
    Pump *p = arg;
    char buf[8192];
    DWORD n;
    for (;;) {
        // Empty messages give ReadFile a successful zero-byte read, even
        // on a read/write handle. Wait for consumption before sending the
        // next one. The independent reader discards output in fixed blocks.
        BOOL ok = p->input ? WriteFile(p->pipe, "", 0, &n, &p->io)
                           : ReadFile(p->pipe, buf, sizeof(buf), &n, &p->io);
        if (!ok && GetLastError() == ERROR_IO_PENDING)
            ok = GetOverlappedResult(p->pipe, &p->io, &n, TRUE);
        if (!ok || (p->input && !FlushFileBuffers(p->pipe)))
            break;
    }
    CloseHandle(p->io.hEvent);
    CloseHandle(p->pipe);
    HeapFree(GetProcessHeap(), 0, p);
    return 0;
}

static BOOL start_pump(HANDLE server, BOOL send_eof) {
    Pump *p = HeapAlloc(GetProcessHeap(), HEAP_ZERO_MEMORY, sizeof(*p));
    if (!p) {
        SetLastError(ERROR_NOT_ENOUGH_MEMORY);
        return FALSE;
    }
    p->input = send_eof;
    if (!DuplicateHandle(GetCurrentProcess(), server, GetCurrentProcess(),
                         &p->pipe, 0, FALSE, DUPLICATE_SAME_ACCESS)) {
        HeapFree(GetProcessHeap(), 0, p);
        return FALSE;
    }
    p->io.hEvent = CreateEventW(NULL, TRUE, FALSE, NULL);
    HANDLE t = p->io.hEvent ? CreateThread(NULL, 0, pump, p, 0, NULL) : NULL;
    if (!t) {
        DWORD err = GetLastError();
        if (p->io.hEvent)
            CloseHandle(p->io.hEvent);
        CloseHandle(p->pipe);
        HeapFree(GetProcessHeap(), 0, p);
        SetLastError(err);
        return FALSE;
    }
    CloseHandle(t);
    return TRUE;
}

static BOOL CALLBACK start_null(PINIT_ONCE once, PVOID param, PVOID *ctx) {
    (void)once;
    (void)param;
    (void)ctx;
    WCHAR name[80];
    swprintf(name, ARRAYSIZE(name), L"\\\\.\\pipe\\LOCAL\\Chicken.Null.%lu", GetCurrentProcessId());
    HANDLE server = CreateNamedPipeW(name,
        PIPE_ACCESS_DUPLEX | FILE_FLAG_OVERLAPPED | FILE_FLAG_FIRST_PIPE_INSTANCE,
        PIPE_TYPE_MESSAGE | PIPE_READMODE_BYTE | PIPE_REJECT_REMOTE_CLIENTS,
        1, 4096, 8192, 0, NULL);
    if (server == INVALID_HANDLE_VALUE)
        return FALSE;
    client = CreateFileW(name, GENERIC_READ | GENERIC_WRITE, 0, NULL,
                         OPEN_EXISTING, SECURITY_SQOS_PRESENT | SECURITY_ANONYMOUS, NULL);
    if (client == INVALID_HANDLE_VALUE || !start_pump(server, FALSE) ||
        !start_pump(server, TRUE)) {
        DWORD err = GetLastError();
        if (client != INVALID_HANDLE_VALUE)
            CloseHandle(client);
        CloseHandle(server);
        SetLastError(err);
        return FALSE;
    }
    CloseHandle(server);
    return TRUE;
}

#endif

static HANDLE open_null(DWORD access, LPSECURITY_ATTRIBUTES sa, DWORD mode, DWORD flags) {
    if (flags & FILE_FLAG_OVERLAPPED) {
        SetLastError(ERROR_NOT_SUPPORTED);
        return INVALID_HANDLE_VALUE;
    }
    if (mode == CREATE_NEW) {
        SetLastError(ERROR_FILE_EXISTS);
        return INVALID_HANDLE_VALUE;
    }
    // Rust OpenOptions::append requests FILE_GENERIC_WRITE minus WRITE_DATA.
    // Every write to this stream is discarded, including append writes.
    const DWORD append = FILE_GENERIC_WRITE & ~FILE_WRITE_DATA;
    if ((access & ~GENERIC_READ) == append || (access & ~GENERIC_READ) == FILE_APPEND_DATA)
        access = (access & GENERIC_READ) | GENERIC_WRITE;
    if ((access != GENERIC_READ && access != GENERIC_WRITE &&
         access != (GENERIC_READ | GENERIC_WRITE)) ||
        (mode != OPEN_EXISTING && mode != OPEN_ALWAYS && mode != CREATE_ALWAYS &&
         mode != TRUNCATE_EXISTING) ||
        ((mode == TRUNCATE_EXISTING || mode == CREATE_ALWAYS) && !(access & GENERIC_WRITE))) {
        SetLastError(ERROR_INVALID_PARAMETER);
        return INVALID_HANDLE_VALUE;
    }
    HANDLE result;
    if (!InitOnceExecuteOnce(&null_once, start_null, NULL, NULL) ||
        !DuplicateHandle(GetCurrentProcess(), client, GetCurrentProcess(), &result,
                         access, sa && sa->bInheritHandle, 0))
        return INVALID_HANDLE_VALUE;
    // OPEN_ALWAYS represents a fresh, empty stream on every open.
    SetLastError(ERROR_SUCCESS);
    return result;
}

// Match only complete DOS device names. Never match a basename, prefix,
// extension, named pipe, UNC share, or arbitrary extended filesystem path.
HANDLE WINAPI chicken_open(LPCWSTR path, DWORD access, DWORD share,
                           LPSECURITY_ATTRIBUTES sa, DWORD mode,
                           DWORD flags, HANDLE tmpl) {
    if (path && (!_wcsicmp(path, L"NUL") || !_wcsicmp(path, L"NUL:") ||
                 !_wcsicmp(path, L"\\\\.\\NUL") || !_wcsicmp(path, L"\\\\?\\NUL")))
        return open_null(access, sa, mode, flags);
    return CreateFileW(path, access, share, sa, mode, flags, tmpl);
}

HANDLE WINAPI chicken_open_a(LPCSTR path, DWORD access, DWORD share,
                             LPSECURITY_ATTRIBUTES sa, DWORD mode,
                             DWORD flags, HANDLE tmpl) {
    if (path && (!_stricmp(path, "NUL") || !_stricmp(path, "NUL:") ||
                 !_stricmp(path, "\\\\.\\NUL") || !_stricmp(path, "\\\\?\\NUL")))
        return open_null(access, sa, mode, flags);
    return CreateFileA(path, access, share, sa, mode, flags, tmpl);
}

#ifndef CHICKEN_PROJECT_TOOL
// Some LPAC tokens cannot translate a file handle to a DOS volume path.
// Use only the kernel-normalized name of this handle within this scratch
// directory. Verify the drive by re-opening and comparing volume and file
// IDs. Never substitute FILE_NAME_OPENED or an unverified caller path.
DWORD WINAPI chicken_path(HANDLE h, LPWSTR out, DWORD size, DWORD flags) {
    DWORD n = GetFinalPathNameByHandleW(h, out, size, flags);
    if (n || flags != (FILE_NAME_NORMALIZED | VOLUME_NAME_DOS) ||
        GetLastError() != ERROR_ACCESS_DENIED)
        return n;

    WCHAR root[MAX_PATH];
    DWORD count = GetEnvironmentVariableW(L"TEMP", root, MAX_PATH);
    if (count < 4 || count >= MAX_PATH || root[1] != L':' || root[2] != L'\\')
        goto fail;
    struct {
        DWORD bytes;
        WCHAR name[32768];
    } info;
    if (!GetFileInformationByHandleEx(h, FileNormalizedNameInfo, &info, sizeof(info))) {
        fprintf(stderr, "Chicken: normalized file name unavailable (%lu)\n", GetLastError());
        goto fail;
    }
    DWORD chars = info.bytes / sizeof(WCHAR);
    if (chars >= ARRAYSIZE(info.name) - 7 || chars < count - 2 ||
        wcsncmp(info.name, root + 2, count - 2) ||
        (chars != count - 2 && info.name[count - 2] != L'\\')) {
        fprintf(stderr, "Chicken: normalized file name outside scratch\n");
        goto fail;
    }
    WCHAR *path = info.name;
    memmove(path + 6, path, info.bytes);
    memcpy(path, L"\\\\?\\", 4 * sizeof(WCHAR));
    memcpy(path + 4, root, 2 * sizeof(WCHAR));
    path[6 + chars] = 0;
    HANDLE check = CreateFileW(path, FILE_READ_ATTRIBUTES,
        FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE, NULL,
        OPEN_EXISTING, FILE_FLAG_BACKUP_SEMANTICS | FILE_FLAG_OPEN_REPARSE_POINT, NULL);
    if (check == INVALID_HANDLE_VALUE) {
        fprintf(stderr, "Chicken: normalized file name check failed (%lu)\n", GetLastError());
        goto fail;
    }
    FILE_ID_INFO a, b;
    BOOL same = GetFileInformationByHandleEx(h, FileIdInfo, &a, sizeof(a)) &&
        GetFileInformationByHandleEx(check, FileIdInfo, &b, sizeof(b)) &&
        a.VolumeSerialNumber == b.VolumeSerialNumber &&
        !memcmp(&a.FileId, &b.FileId, sizeof(a.FileId));
    CloseHandle(check);
    if (!same) {
        fprintf(stderr, "Chicken: file identity check failed\n");
        goto fail;
    }
    if (chars + 6 >= size)
        return chars + 7;
    memcpy(out, path, (chars + 7) * sizeof(WCHAR));
    return chars + 6;
fail:
    SetLastError(ERROR_ACCESS_DENIED);
    return 0;
}
#endif

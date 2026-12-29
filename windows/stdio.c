// Child stdio for Chicken's Windows Cargo and host build scripts.
// No broker callbacks, inherited host handles or scratch files. A read end
// with no writers gives EOF. Share a bounded discard pipe within the parent.
#define WIN32_LEAN_AND_MEAN
#define _WIN32_WINNT 0x0A00
#define NTDDI_VERSION 0x0A000007
#include <windows.h>
#include <stdio.h>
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

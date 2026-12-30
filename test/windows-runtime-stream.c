// An ordinary vendor-style program. No Chicken headers, imports or options.
// Select the device at runtime, using a documented environment override.
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <stdio.h>

int main(void) {
    typedef HANDLE (WINAPI *OpenFileW)(LPCWSTR,DWORD,DWORD,LPSECURITY_ATTRIBUTES,DWORD,DWORD,HANDLE);
    OpenFileW openFile = (OpenFileW)GetProcAddress(GetModuleHandleW(L"kernel32.dll"), "CreateFileW");
    if (!openFile) return 1;
    WCHAR path[128];
    DWORD size = GetEnvironmentVariableW(L"VENDOR_NULL_DEVICE", path, ARRAYSIZE(path));
    if (size >= ARRAYSIZE(path)) return 2;
    HANDLE h = openFile(size ? path : L"NUL", GENERIC_READ | GENERIC_WRITE,
                        FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0, NULL);
    if (h == INVALID_HANDLE_VALUE) return 3;
    DWORD type = GetFileType(h), n;
    char data[16384] = {0};
    for (int i = 0; i < 4; ++i) {
        if (!WriteFile(h, data, sizeof(data), &n, NULL) || n != sizeof(data)) return 4;
        if (!ReadFile(h, data, sizeof(data), &n, NULL) || n != 0) return 5;
    }
    CloseHandle(h);
    if (openFile(L".ordinary-container", GENERIC_READ, FILE_SHARE_READ, NULL,
                 OPEN_EXISTING, 0, NULL) != INVALID_HANDLE_VALUE ||
        GetLastError() != ERROR_ACCESS_DENIED) return 6;
    if (type != (size ? FILE_TYPE_PIPE : FILE_TYPE_CHAR)) return 7;
    puts(size ? "private" : "native");
    return 0;
}

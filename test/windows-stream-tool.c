// Standalone fixture compiled once before the SDK registers it.
// It has no Chicken imports and uses only its documented CLI options.
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <string.h>
#include <stdio.h>

int main(int argc, char **argv) {
    if (argc != 6 || strcmp(argv[1], "-i") || strncmp(argv[3], "--output=", 9) ||
        strcmp(argv[4], "NUL") || strcmp(argv[5], "with spaces & more")) return 1;
    HANDLE in = CreateFileA(argv[2], GENERIC_READ, 0, NULL, OPEN_EXISTING, 0, NULL);
    HANDLE out = CreateFileA(argv[3]+9, GENERIC_WRITE, 0, NULL, OPEN_EXISTING, 0, NULL);
    if (GetFileType(in) != FILE_TYPE_PIPE || GetFileType(out) != FILE_TYPE_PIPE) return 2;
    char data[16384] = {0};
    DWORD n;
    if (!ReadFile(in, data, sizeof(data), &n, NULL) || n) return 3;
    if (!WriteFile(out, data, sizeof(data), &n, NULL) || n != sizeof(data)) return 4;
    CloseHandle(in);
    CloseHandle(out);
    if (CreateFileA(".ordinary-container", GENERIC_READ, FILE_SHARE_READ, NULL,
                    OPEN_EXISTING, 0, NULL) != INVALID_HANDLE_VALUE ||
        GetLastError() != ERROR_ACCESS_DENIED) return 5;
    puts("unchanged");
    return 17;
}

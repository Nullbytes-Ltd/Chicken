# Run in the initiating CMake job before invoking a filter. The broker's
# "private" result can also mean that only shell redirection failed.
if(NOT "$ENV{CHICKEN_WINDOWS_NUL}" STREQUAL EXPECTED_NUL)
  message(FATAL_ERROR "Expected ${EXPECTED_NUL} NUL access inside the project LPAC")
endif()
if(DEFINED ENV{CHICKEN_DISTRIBUTE})
  message(FATAL_ERROR "Ordinary compilation must stay on the initiator")
endif()

# This test program uses Win32 directly, without Chicken's stream adapters.
try_run(nul_status compiled SOURCE_FROM_CONTENT probe.c [=[
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
int main(void) {
    const wchar_t *names[] = {L"NUL", L"\\\\.\\NUL"};
    int denied = 0;
    for (int i = 0; i < 2; ++i) {
        HANDLE h = CreateFileW(names[i], GENERIC_READ | GENERIC_WRITE,
            FILE_SHARE_READ | FILE_SHARE_WRITE, NULL, OPEN_EXISTING, 0, NULL);
        if (h == INVALID_HANDLE_VALUE) {
            if (GetLastError() != ERROR_ACCESS_DENIED) return 2;
            ++denied;
        } else {
            if (GetFileType(h) != FILE_TYPE_CHAR) return 3;
            CloseHandle(h);
        }
    }
    return denied == 2 ? 5 : denied == 0 ? 0 : 4;
}
]=] NO_CACHE)
if(NOT compiled OR NOT ((EXPECTED_NUL STREQUAL "private" AND nul_status STREQUAL "5")
                    OR (EXPECTED_NUL STREQUAL "native" AND nul_status STREQUAL "0")))
  message(FATAL_ERROR "Expected ${EXPECTED_NUL} device access, got probe result ${nul_status}")
endif()

package winbatch

import "golang.org/x/sys/windows"

// NativeNUL verifies the ordinary Win32 device under the caller's token.
// Use the OS binding directly, independent of the SDK's stream adapters.
func NativeNUL() bool {
	for _, name := range []string{"NUL", `\\.\NUL`} {
		h, err := windows.CreateFile(windows.StringToUTF16Ptr(name), windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			return false
		}
		defer windows.CloseHandle(h)
		if kind, err := windows.GetFileType(h); err != nil || kind != windows.FILE_TYPE_CHAR {
			return false
		}
		buf := []byte{1}
		var n uint32
		if err := windows.WriteFile(h, buf, &n, nil); err != nil || n != 1 {
			return false
		}
		if err := windows.ReadFile(h, buf, &n, nil); err != nil || n != 0 {
			return false
		}
	}
	return true
}

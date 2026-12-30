// Package winfilter resolves owner-installed filters in the read-only SDK.
package winfilter

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"golang.org/x/sys/windows"
)

// Open holds a read-only share through process creation. Installation
// checked signing trust and pinned the complete file, including its signature.
// Neither the agent nor the LPAC needs a network signature lookup.
func Open(root, name string) (string, *os.File, error) {
	exe := name + ".exe"
	prefix := "nul-filter-v1:" + name + ":"
	if !job.FilterName(name) || !filepath.IsLocal(exe) {
		return "", nil, errors.New("invalid NUL filter alias")
	}
	dir := filepath.Join(root, "tools", "programs", exe)
	mode, err := os.ReadFile(filepath.Join(dir, "stream.txt"))
	if err != nil || string(mode) != "native" {
		return "", nil, fmt.Errorf("%s requires a native NUL registration", name)
	}
	pin, err := os.ReadFile(filepath.Join(dir, "filter.sha256"))
	kind := prefix + string(pin)
	if _, _, valid := job.NULFilter(kind); err != nil || !valid {
		return "", nil, fmt.Errorf("%s has no valid signed -RemoteFilter registration", name)
	}
	path := filepath.Join(dir, exe)
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", nil, err
	}
	h, err := windows.CreateFile(ptr, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return "", nil, err
	}
	f := os.NewFile(uintptr(h), path)
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil || fmt.Sprintf("%x", sum.Sum(nil)) != string(pin) {
		f.Close()
		return "", nil, fmt.Errorf("%s signed filter checksum mismatch", name)
	}
	return kind, f, nil
}

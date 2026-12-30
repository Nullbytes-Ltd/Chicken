// Package winfilter resolves owner-installed filters in the read-only SDK.
package winfilter

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"golang.org/x/sys/windows"
)

type Tool struct {
	*os.File
	Args []string
}

var literal = regexp.MustCompile(`^(?:--?|/)?[a-zA-Z0-9][a-zA-Z0-9_.+-]{0,62}(?:[=:][a-zA-Z0-9][a-zA-Z0-9_.+-]{0,62})?$`)
var slot = regexp.MustCompile(`^\{(input|output):([1-8])\}$`)

// Slots maps each numbered slot to its position in the immutable argument
// list. A registration must declare contiguous inputs and outputs from 1.
func Slots(args []string) (inputs, outputs []int, err error) {
	bad := errors.New("expected unique, contiguous numbered input and output slots")
	positions := [2][job.MaxFilterFiles]int{}
	for pos, token := range args {
		m := slot.FindStringSubmatch(token)
		if m == nil {
			if !literal.MatchString(token) {
				return nil, nil, bad
			}
			continue
		}
		group := 0
		if m[1] == "output" {
			group = 1
		}
		index := int(m[2][0] - '1')
		if positions[group][index] != 0 {
			return nil, nil, bad
		}
		positions[group][index] = pos + 1
	}
	for group, dst := range []*[]int{&inputs, &outputs} {
		for i, pos := range positions[group] {
			if pos == 0 {
				continue
			}
			if i != len(*dst) {
				return nil, nil, bad
			}
			*dst = append(*dst, pos-1)
		}
		if len(*dst) == 0 {
			return nil, nil, bad
		}
	}
	return inputs, outputs, nil
}

// Profile reads the installed argument list. The operation includes the
// digest of the exact tokens, including ordering and placeholder positions.
func Profile(dir, name string) (string, []string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "filter.sha256"))
	if err != nil {
		return "", nil, fmt.Errorf("%s has no valid signed -RemoteFilter registration", name)
	}
	pin, v2 := strings.CutPrefix(string(raw), "v2:")
	v3 := false
	if !v2 {
		pin, v3 = strings.CutPrefix(string(raw), "v3:")
	}
	kind := "nul-filter-v1:" + name + ":" + pin
	if _, _, ok := job.NULFilter(kind); !ok {
		return "", nil, errors.New("invalid filter pin")
	}
	if !v2 && !v3 {
		return kind, nil, nil
	}
	f, err := os.Open(filepath.Join(dir, "filter.args"))
	if err != nil {
		return "", nil, err
	}
	defer f.Close()
	data, err := job.Read(f, 32*130)
	if err != nil {
		return "", nil, err
	}
	kind = fmt.Sprintf("nul-filter-v2:%s:%s:%x", name, pin, sha256.Sum256(data))
	if len(data) == 0 && !v3 {
		return kind, nil, nil
	}
	args := strings.Split(string(data), "\n")
	if len(args) > 32 {
		return "", nil, errors.New("too many filter arguments")
	}
	if v3 {
		in, out, err := Slots(args)
		if err != nil {
			return "", nil, err
		}
		kind = fmt.Sprintf("nul-filter-v3:%s:%s:%x:%dx%d", name, pin, sha256.Sum256(data), len(in), len(out))
		return kind, args, nil
	}
	seen := map[string]bool{}
	for _, token := range args {
		switch token {
		case "{input}", "{output}":
			if seen[token] {
				return "", nil, errors.New("duplicate file placeholder")
			}
			seen[token] = true
		default:
			if !literal.MatchString(token) {
				return "", nil, errors.New("invalid fixed filter argument")
			}
		}
	}
	return kind, args, nil
}

// Open holds a read-only share through process creation. Installation
// checked signing trust and pinned the complete file, including its signature.
// Neither the agent nor the LPAC needs a network signature lookup.
func Open(root, name string) (string, *Tool, error) {
	exe := name + ".exe"
	if !job.FilterName(name) || !filepath.IsLocal(exe) {
		return "", nil, errors.New("invalid NUL filter alias")
	}
	dir := filepath.Join(root, "tools", "programs", exe)
	mode, err := os.ReadFile(filepath.Join(dir, "stream.txt"))
	if err != nil || string(mode) != "native" {
		return "", nil, fmt.Errorf("%s requires a native NUL registration", name)
	}
	kind, args, err := Profile(dir, name)
	if err != nil {
		return "", nil, err
	}
	_, pin, _ := job.NULFilter(kind)
	path := filepath.Join(dir, exe)
	f, err := ReadRegular(path)
	if err != nil {
		return "", nil, err
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil || fmt.Sprintf("%x", sum.Sum(nil)) != pin {
		f.Close()
		return "", nil, fmt.Errorf("%s signed filter checksum mismatch", name)
	}
	return kind, &Tool{File: f, Args: args}, nil
}

// ReadRegular keeps the checked file locked against concurrent writers.
func ReadRegular(path string) (*os.File, error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(ptr, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	var info windows.ByHandleFileInformation
	if typ, err := windows.GetFileType(h); err != nil || typ != windows.FILE_TYPE_DISK ||
		windows.GetFileInformationByHandle(h, &info) != nil || info.NumberOfLinks != 1 ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		f.Close()
		return nil, errors.New("expected a regular file with one link")
	}
	return f, nil
}

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/windows"

	"github.com/Nullbytes-Ltd/Chicken/internal/winbatch"
)

var runnerName = regexp.MustCompile(`^Chicken\.Runner\.[a-f0-9]{32}$`)

type batchCopies struct {
	root, pipe, sdk string
	remaining       int
	names           map[string]string
	files           []string
}

func (c *batchCopies) close() {
	for _, name := range c.files {
		os.Remove(name)
	}
}

// Open only regular files in this job. Reject reparse points, device paths,
// streams and hard links. All I/O occurs in the caller's LPAC.
func (c *batchCopies) read(path string) (string, error) {
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		p, err := windows.UTF16PtrFromString(dir)
		if err != nil {
			return "", err
		}
		attr, err := windows.GetFileAttributes(p)
		if err != nil {
			return "", err
		}
		if attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return "", errors.New("batch directory is a reparse point")
		}
		if strings.EqualFold(dir, c.root) {
			break
		}
		if filepath.Dir(dir) == dir {
			return "", errors.New("batch path outside workspace")
		}
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return "", err
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &info); err != nil {
		return "", err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 || info.NumberOfLinks != 1 {
		return "", errors.New("expected a regular batch file with one link")
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(c.remaining)+1))
	if err != nil {
		return "", err
	}
	if len(data) > c.remaining {
		return "", errors.New("batch scripts exceed project size limit")
	}
	c.remaining -= len(data)
	return string(data), nil
}

func (c *batchCopies) stage(name, parent string, depth int) (string, error) {
	if parent != "" && len(name) >= 5 && strings.EqualFold(name[:5], "%~dp0") {
		name = filepath.Join(filepath.Dir(parent), name[5:])
	}
	if strings.ContainsAny(name, `%!*?^`) || strings.HasPrefix(name, `\\`) {
		return "", nil
	}
	path, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(c.root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return "", nil
	}
	key := strings.ToLower(path)
	if staged, ok := c.names[key]; ok {
		return staged, nil
	}
	if depth > 8 || len(c.names) >= 32 {
		return "", errors.New("too many nested project scripts")
	}
	c.names[key] = ""
	original, err := c.read(path)
	if os.IsNotExist(err) {
		return "", nil
	} // cmd resolves PATH and reports missing commands.
	if err != nil {
		return "", fmt.Errorf("read batch %s: %w", rel, err)
	}
	body, err := winbatch.Rewrite(original, c.pipe, c.sdk, c.remaining)
	if err != nil {
		return "", err
	}
	body, err = winbatch.Scripts(body, func(child string) (string, error) {
		return c.stage(child, path, depth+1)
	})
	if err != nil || body == original {
		return "", err
	}
	if growth := len(body) - len(original); growth > 0 {
		c.remaining -= growth
	}
	if c.remaining < 0 {
		return "", errors.New("expanded batch scripts exceed project size limit")
	}
	f, err := os.CreateTemp(filepath.Dir(path), "ck-*"+filepath.Ext(path))
	if err != nil {
		return "", err
	}
	c.files = append(c.files, f.Name())
	_, err = f.WriteString(body)
	closeErr := f.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	base := filepath.Base(f.Name())
	c.names[key] = base
	return base, nil
}

// Read generated scripts at invocation time, including literal CALL chains.
// A private sibling preserves %~dp0. Never replace a generator's file.
func (c *batchCopies) command(raw string) (string, error) {
	prefix := invocation.FindString(raw)
	if prefix == "" || !runnerName.MatchString(filepath.Base(c.root)) ||
		!filepath.IsAbs(c.root) || len(filepath.VolumeName(c.root)) != 2 {
		return raw, nil
	}
	start, end := len(prefix), len(strings.TrimRight(raw, " \t"))
	if end <= start {
		return raw, nil
	}
	if end > start+1 && raw[start] == '"' && raw[end-1] == '"' && !quotedScript(raw[start:end]) {
		start++
		end--
	}
	body, err := winbatch.Scripts(raw[start:end], func(path string) (string, error) { return c.stage(path, "", 0) })
	if err != nil {
		return "", err
	}
	result := raw[:start] + body + raw[end:]
	if result != raw && len(result) > 8191 {
		return "", errors.New("expanded batch command too long")
	}
	return result, nil
}

// cmd /C "path with spaces.cmd" can quote the filename alone. An outer
// pair around a command such as "call script.cmd" is handled separately.
func quotedScript(s string) bool {
	if strings.Count(s, `"`) != 2 || strings.ContainsAny(s, "&|<>") || strings.HasPrefix(strings.ToLower(s[1:]), "call ") {
		return false
	}
	ext := filepath.Ext(s[1 : len(s)-1])
	return strings.EqualFold(ext, ".cmd") || strings.EqualFold(ext, ".bat")
}

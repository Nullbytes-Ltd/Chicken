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
	dirs            map[string]windows.Handle
}

func (c *batchCopies) close() {
	for _, name := range c.files {
		os.Remove(name)
	}
	for _, h := range c.dirs {
		windows.CloseHandle(h)
	}
	c.files, c.dirs = nil, nil
}

// Pin directories from the root down without sharing delete access.
// A checked directory cannot be renamed away before sibling creation.
func (c *batchCopies) pin(dir string) error {
	if c.dirs == nil {
		c.dirs = make(map[string]windows.Handle)
	}
	if _, ok := c.dirs[dir]; ok {
		return nil
	}
	if !strings.EqualFold(dir, c.root) {
		parent := filepath.Dir(dir)
		if parent == dir {
			return errors.New("batch path outside workspace")
		}
		if err := c.pin(parent); err != nil {
			return err
		}
	}
	if len(c.dirs) >= 128 {
		return errors.New("too many batch directories")
	}
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &info); err != nil || info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != windows.FILE_ATTRIBUTE_DIRECTORY {
		windows.CloseHandle(h)
		return errors.New("unsafe batch directory")
	}
	c.dirs[dir] = h
	return nil
}

// Open only regular files in this job. Reject reparse points, device paths,
// streams and hard links. All I/O occurs in the caller's LPAC.
func (c *batchCopies) read(path string) (string, error) {
	if err := c.pin(filepath.Dir(path)); err != nil {
		return "", err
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
	if strings.HasPrefix(name, `\\`) || strings.HasPrefix(name, "//") {
		return "", nil
	}
	path, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(c.root, path)
	if err != nil || !filepath.IsLocal(rel) || strings.Count(rel, `\`) >= 128 || strings.ContainsAny(rel, `%!*?^`) {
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
	// cmd resolves PATH and reports missing commands.
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read batch %s: %w", rel, err)
	}
	body, err := winbatch.Rewrite(original, c.pipe, c.sdk, c.remaining)
	if err != nil {
		return "", err
	}
	c.remaining -= len(body) - len(original)
	before := len(body)
	body, err = winbatch.Scripts(body, c.remaining, func(child string) (string, error) {
		return c.stage(child, path, depth+1)
	})
	if err != nil || body == original {
		return "", err
	}
	if growth := len(body) - before; growth > 0 {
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

func (c *batchCopies) validRoot() bool {
	return runnerName.MatchString(filepath.Base(c.root)) && filepath.IsAbs(c.root) && len(filepath.VolumeName(c.root)) == 2
}

// A generator can pass this result to a tool that insists on calling the
// system interpreter itself. Keep copies only in the disposable workspace.
func (c *batchCopies) prepare(args []string) error {
	if len(args) != 1 || !c.validRoot() {
		return errors.New("expected one generated project batch file")
	}
	path, err := filepath.Abs(args[0])
	if err != nil {
		return err
	}
	ext := filepath.Ext(path)
	if !strings.EqualFold(ext, ".bat") && !strings.EqualFold(ext, ".cmd") {
		return errors.New("expected a .cmd or .bat script")
	}
	name, err := c.stage(path, "", 0)
	if err != nil {
		return err
	}
	if _, ok := c.names[strings.ToLower(path)]; !ok {
		return errors.New("expected a literal script path in the project workspace")
	}
	if name != "" {
		path = filepath.Join(filepath.Dir(path), name)
	}
	if f, err := os.Lstat(path); err != nil || !f.Mode().IsRegular() {
		return errors.New("missing project script")
	}
	if _, err := fmt.Println(path); err != nil {
		return err
	}
	c.files = nil // Job teardown owns the copies from this point.
	return nil
}

// Read generated scripts at invocation time, including literal CALL chains.
// A private sibling preserves %~dp0. Never replace a generator's file.
func (c *batchCopies) command(raw string) (string, error) {
	prefix := invocation.FindString(raw)
	if prefix == "" || !c.validRoot() {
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
	body, err := winbatch.Scripts(raw[start:end], 8191-len(raw), func(path string) (string, error) { return c.stage(path, "", 0) })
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
	first, _, ok := strings.Cut(s[1:], `"`)
	if !ok || strings.HasPrefix(strings.ToLower(first), "call ") || strings.ContainsAny(first, "&|<>") {
		return false
	}
	ext := filepath.Ext(first)
	return strings.EqualFold(ext, ".cmd") || strings.EqualFold(ext, ".bat")
}

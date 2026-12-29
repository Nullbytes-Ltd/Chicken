package main

import (
	"io/fs"
	"os"

	"github.com/tetratelabs/wazero/experimental/sys"
	"github.com/tetratelabs/wazero/experimental/sysfs"
)

// A plain directory mount follows arbitrary symlinks. Scope every writable
// operation to the preopened OUT_DIR, including creation and rename. Link
// creation and mode changes remain unsupported.
type outputFS struct {
	*sysfs.AdaptFS
	root *os.Root
}

func newOutput(root *os.Root) *outputFS {
	return &outputFS{&sysfs.AdaptFS{FS: root.FS()}, root}
}

type openFunc func(string) (fs.File, error)

func (f openFunc) Open(name string) (fs.File, error) { return f(name) }

func (o *outputFS) OpenFile(name string, flags sys.Oflag, perm fs.FileMode) (sys.File, sys.Errno) {
	var mode int
	if flags&sys.O_WRONLY != 0 {
		mode = os.O_WRONLY
	} else if flags&sys.O_RDWR != 0 {
		mode = os.O_RDWR
	}
	if flags&sys.O_CREAT != 0 {
		mode |= os.O_CREATE
	}
	if flags&sys.O_EXCL != 0 {
		mode |= os.O_EXCL
	}
	if flags&sys.O_APPEND != 0 {
		mode |= os.O_APPEND
	}
	if flags&sys.O_TRUNC != 0 {
		mode |= os.O_TRUNC
	}
	adapter := sysfs.AdaptFS{FS: openFunc(func(path string) (fs.File, error) {
		return o.root.OpenFile(path, mode, 0600)
	})}
	return adapter.OpenFile(name, flags, perm)
}

func (o *outputFS) Mkdir(path string, _ fs.FileMode) sys.Errno {
	return sys.UnwrapOSError(o.root.Mkdir(path, 0700))
}
func (o *outputFS) Rename(from, to string) sys.Errno {
	return sys.UnwrapOSError(o.root.Rename(from, to))
}
func (o *outputFS) Unlink(path string) sys.Errno { return sys.UnwrapOSError(o.root.Remove(path)) }
func (o *outputFS) Rmdir(path string) sys.Errno  { return sys.UnwrapOSError(o.root.Remove(path)) }

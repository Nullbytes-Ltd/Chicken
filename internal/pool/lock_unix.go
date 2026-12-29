//go:build darwin || linux

package pool

import (
	"os"
	"path/filepath"
	"syscall"
)

// Lock files are never renamed. The kernel releases them on process death.
func (p *Pool) lock(name string, nonblock bool) (func(), error) {
	flags := 0
	if nonblock {
		flags = syscall.LOCK_NB
	}
	f, err := os.OpenFile(filepath.Join(p.Dir, name), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|flags); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

var errLocked = syscall.EWOULDBLOCK
var replaceLedger = os.Rename

func syncLedgerDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

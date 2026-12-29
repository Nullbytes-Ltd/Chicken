package pool

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
func readSample() (sample, error) {
	var s sample
	cpu, err := os.ReadFile("/proc/stat")
	if err != nil {
		return s, err
	}
	fields := strings.Fields(strings.SplitN(string(cpu), "\n", 2)[0])
	if len(fields) < 9 || fields[0] != "cpu" {
		return s, errors.New("CPU counters unavailable")
	}
	for i, v := range fields[1:9] {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return s, err
		}
		s.total += n
		if i == 3 {
			s.idle = n
		}
	}
	mem, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return s, err
	}
	for _, line := range strings.Split(string(mem), "\n") {
		if strings.HasPrefix(line, "MemAvailable:") {
			_, err = fmt.Sscanf(line, "MemAvailable: %d kB", &s.available)
			return s, err
		}
	}
	return s, errors.New("memory counters unavailable")
}

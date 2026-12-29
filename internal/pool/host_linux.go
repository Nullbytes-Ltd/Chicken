package pool

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Lock files are never renamed. The kernel releases them on process death.
func (p *Pool) lock(name string, flags int) (func(), error) {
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

func (p *Pool) acquire() (int, func(), error) {
	for i := 0; i < p.Policy.Slots; i++ {
		unlock, err := p.lock(fmt.Sprintf("slot-%d", i), syscall.LOCK_NB)
		if err == nil {
			return i, unlock, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return 0, nil, err
		}
	}
	return 0, nil, ErrBusy
}

func (p *Pool) adjust(delta int64) (int64, error) {
	release, err := p.lock("ledger.lock", 0)
	if err != nil {
		return 0, err
	}
	defer release()
	path := filepath.Join(p.Dir, "spent")
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || n < 0 || n > 1e12 || n+delta < 0 {
		return 0, errors.New("corrupt credit ledger")
	}
	if delta == 0 {
		return n, nil
	}
	if delta > 0 && n+delta > p.Policy.Credits {
		return n, ErrCredits
	}
	f, err := os.CreateTemp(p.Dir, ".spent-")
	if err != nil {
		return 0, err
	}
	defer os.Remove(f.Name())
	if _, err = fmt.Fprintln(f, n+delta); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return 0, err
	}
	if closeErr != nil {
		return 0, closeErr
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return 0, err
	}
	d, err := os.Open(p.Dir)
	if err != nil {
		return 0, err
	}
	defer d.Close()
	return n + delta, d.Sync()
}

type sample struct{ idle, total, available int64 }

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

func (p Policy) spare(a, b sample) bool {
	ticks, idle := b.total-a.total, b.idle-a.idle
	// Count I/O wait as busy and keep a GiB free beyond the entire pool.
	return ticks > 0 && idle >= 0 && idle <= ticks && idle*100 >= ticks*35 &&
		b.available >= int64(p.Memory+1024)*1024
}

// On admission the measured idle capacity must also cover the pool's
// entire configured CPU budget. Running jobs count as busy on later probes.
func (p Policy) fitsCPU(a, b sample, cores int) bool {
	return (b.idle-a.idle)*int64(cores)*1000 >= (b.total-a.total)*int64(p.CPU)
}

func newProbe(p Policy) func(context.Context) error {
	var last sample
	return func(ctx context.Context) error {
		if p.AllowBusy {
			return ctx.Err()
		}
		var err error
		first := last.total == 0
		if first {
			last, err = readSample()
			if err != nil {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(250 * time.Millisecond):
			}
		}
		now, err := readSample()
		if err != nil {
			return err
		}
		if !p.spare(last, now) || (first && !p.fitsCPU(last, now, runtime.NumCPU())) {
			return ErrBusy
		}
		last = now
		return nil
	}
}

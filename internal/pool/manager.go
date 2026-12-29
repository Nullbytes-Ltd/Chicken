//go:build darwin || linux || windows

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
	"time"
)

func (p *Pool) acquire() (int, func(), error) {
	for i := 0; i < p.Policy.Slots; i++ {
		unlock, err := p.lock(fmt.Sprintf("slot-%d", i), true)
		if err == nil {
			return i, unlock, nil
		}
		if !errors.Is(err, errLocked) {
			return 0, nil, err
		}
	}
	return 0, nil, ErrBusy
}

func (p *Pool) adjust(delta int64) (int64, error) {
	release, err := p.lock("ledger.lock", false)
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
	if err = replaceLedger(f.Name(), path); err != nil {
		return 0, err
	}
	return n + delta, syncLedgerDir(p.Dir)
}

type sample struct{ idle, total, available int64 }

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

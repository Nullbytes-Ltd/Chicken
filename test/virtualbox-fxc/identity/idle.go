package main

import (
	"errors"
	"fmt"
	"time"
)

// These are admission checks for the dedicated guest, separate from the
// unmodified Chicken pool. A link-up can trigger delayed work on Windows.
type window struct {
	minimum, consecutive, limit int // seconds
	idlePercent                 uint64
}

var (
	afterLink = window{60, 15, 120, 70}
	// Reserve more headroom at dispatch for compiler and Windows service bursts.
	beforeRun = window{8, 8, 25, 80}
)

type counters struct {
	idle, total, freeMiB uint64
}

type quietPeriod struct {
	count            int
	minIdle, minFree uint64
}

func (q *quietPeriod) observe(prev, curr counters, elapsed time.Duration, w window) {
	if elapsed < time.Second || elapsed > 2*time.Second || curr.total <= prev.total || curr.idle < prev.idle {
		*q = quietPeriod{}
		return
	}
	idle, total := curr.idle-prev.idle, curr.total-prev.total
	// Leave at least 2 GiB free before admission. The dedicated pool
	// requires 768 MiB plus 1 GiB of headroom during the entire build.
	if idle > total || idle*100 < total*w.idlePercent || curr.freeMiB < 2048 {
		*q = quietPeriod{}
		return
	}
	pct := idle * 100 / total
	if q.count == 0 {
		q.minIdle, q.minFree = pct, curr.freeMiB
	}
	q.count++
	q.minIdle, q.minFree = min(q.minIdle, pct), min(q.minFree, curr.freeMiB)
}

func (w window) ready(elapsed time.Duration, q quietPeriod) bool {
	return elapsed >= time.Duration(w.minimum)*time.Second &&
		elapsed <= time.Duration(w.limit)*time.Second && q.count >= w.consecutive
}

func waitIdle(w window) error {
	prev, err := readCounters()
	if err != nil {
		return err
	}
	var q quietPeriod
	start := time.Now()
	last := start
	for time.Since(start) < time.Duration(w.limit)*time.Second {
		time.Sleep(time.Second)
		curr, err := readCounters()
		if err != nil {
			return err
		}
		now := time.Now()
		q.observe(prev, curr, now.Sub(last), w)
		if w.ready(now.Sub(start), q) {
			fmt.Printf("%d %d %d\n", int(now.Sub(start)/time.Second), q.minIdle, q.minFree)
			return nil
		}
		prev, last = curr, now
	}
	return errors.New("no sustained CPU and memory headroom")
}

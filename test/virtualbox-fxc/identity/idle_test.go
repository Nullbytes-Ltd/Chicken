package main

import (
	"testing"
	"time"
)

func TestNetworkStartup(t *testing.T) {
	// Delayed background activity can follow an apparently quiet link-up.
	// Even a full quiet window early in the minute must not admit a job.
	var q quietPeriod
	for sec := 1; sec <= 72; sec++ {
		idle := uint64(85)
		if sec == 3 || sec == 30 || sec == 57 {
			idle = 37
		}
		q.observe(counters{}, counters{idle, 100, 4400}, time.Second, afterLink)
		if afterLink.ready(time.Duration(sec)*time.Second, q) != (sec == 72) {
			t.Fatalf("unexpected admission at %ds, %+v", sec, q)
		}
	}
	if afterLink.ready(121*time.Second, q) {
		t.Fatal("late preflight accepted")
	}
}

func TestFreshWindow(t *testing.T) {
	var q quietPeriod
	for i := 1; i <= 8; i++ {
		q.observe(counters{}, counters{80, 100, 2048}, time.Second, beforeRun)
		if beforeRun.ready(time.Duration(i)*time.Second, q) != (i == 8) {
			t.Fatal("wrong fresh interval")
		}
	}
	if q.minIdle != 80 || q.minFree != 2048 || beforeRun.ready(26*time.Second, q) {
		t.Fatalf("unexpected evidence or timeout: %+v", q)
	}
	for _, s := range []struct {
		c counters
		d time.Duration
	}{
		{counters{79, 100, 4096}, time.Second},
		{counters{80, 100, 2047}, time.Second},
		{counters{0, 0, 4096}, time.Second},
		{counters{110, 100, 4096}, time.Second},
		{counters{100, 100, 4096}, 4 * time.Second},
		{counters{100, 100, 4096}, time.Millisecond},
	} {
		reset := q
		reset.observe(counters{}, s.c, s.d, beforeRun)
		if reset != (quietPeriod{}) {
			t.Errorf("kept stale readings after %+v", s)
		}
	}
}

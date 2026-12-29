//go:build darwin || linux || windows

package pool

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

func TestPressure(t *testing.T) {
	if s, err := readSample(); err != nil || s.available == 0 || s.total <= 0 {
		t.Fatal("host metrics unavailable", s, err)
	}
	last := sample{total: 500, idle: 200}
	now := sample{total: 600, idle: 240, available: 4 << 20}
	if Default.fitsCPU(last, now, 1) || !Default.fitsCPU(last, now, 2) {
		t.Fatal("wrong CPU headroom")
	}
	if !Default.spare(last, sample{total: 600, idle: 280, available: 4 << 20}) {
		t.Error("rejected spare host")
	}
	for _, s := range []sample{{total: 600, idle: 230, available: 4 << 20}, {total: 600, idle: 290, available: 1 << 20}, last} {
		if Default.spare(last, s) {
			t.Error("unsafe sample accepted")
		}
	}
}

func testPool(t *testing.T) *Pool {
	t.Helper()
	dir := t.TempDir()
	if err := Init(dir); err != nil {
		t.Fatal(err)
	}
	p, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p.Policy.AllowBusy = true
	return p
}

func TestSharedSlotAndSettlement(t *testing.T) {
	p := testPool(t)
	q := *p
	j := job.Job{Kind: job.C, Input: job.File{Name: "a.c", Data: []byte("a")}}
	blocked := func(context.Context, int, job.Job) ([]byte, error) { t.Fatal("should never have run"); return nil, nil }
	got := p.Run(context.Background(), j, func(ctx context.Context, slot int, _ job.Job) ([]byte, error) {
		if q.Run(ctx, j, blocked).Error != ErrBusy.Error() {
			t.Fatal("slot was not locked")
		}
		n, err := q.Spent()
		if err != nil || n != p.Policy.Cost(1, 45*time.Second) {
			t.Fatal("missing reservation", n, err)
		}
		return nil, errors.New("compilation failed")
	})
	if got.Error == "" || got.Credits <= 0 {
		t.Fatal("failure was free")
	}
	if err := Init(p.Dir); err == nil {
		t.Fatal("init reset a live pool")
	}
	restarted, err := Open(p.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := restarted.Spent(); err != nil || n != got.Credits {
		t.Fatal("settlement lost", n, err)
	}
	p.Policy.Credits = got.Credits
	if p.Run(context.Background(), j, blocked).Error != ErrCredits.Error() {
		t.Fatal("budget exceeded")
	}
	if err := os.WriteFile(filepath.Join(p.Dir, "spent"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = p.Spent(); err == nil {
		t.Fatal("corrupt ledger accepted")
	}
}

func TestConcurrentReservations(t *testing.T) {
	p := testPool(t)
	p.Policy.Credits = 100
	var wg sync.WaitGroup
	success := make(chan bool, 20)
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := p.adjust(60)
			if err == nil {
				success <- true
			} else if !errors.Is(err, ErrCredits) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if len(success) != 1 {
		t.Fatalf("admitted %d requests", len(success))
	}
}

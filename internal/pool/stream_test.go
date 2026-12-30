//go:build darwin || linux || windows

package pool

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

func TestStreamAdmissionAndCredits(t *testing.T) {
	p := testPool(t)
	if p.Policy.PreprocessedLimit() != job.MaxPreprocessed {
		t.Fatal("wrong default limit")
	}
	p.Policy.Slots, p.Policy.Memory = 2, 512
	if p.Policy.PreprocessedLimit() != 16<<20 {
		t.Fatal("limit must use per-slot RAM")
	}
	ctx := context.Background()
	blocked := func(context.Context, int, job.Job) ([]byte, error) { t.Fatal("admitted above limit"); return nil, nil }
	makeUnit := func(size int) job.Job {
		j, err := job.StreamUnit(job.PreCPP, nil, size, strings.NewReader(""))
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	if r := p.Run(ctx, makeUnit((16<<20)+1), blocked); r.Error == "" || r.Credits != 0 {
		t.Fatal(r)
	}
	j := makeUnit(16 << 20)
	maxCost := p.Policy.Cost(j.Size(), time.Duration(p.Policy.Seconds)*time.Second)
	p.Policy.Credits = maxCost - 1
	if r := p.Run(ctx, j, blocked); r.Error != ErrCredits.Error() {
		t.Fatal(r)
	}
	p.Policy.Credits = maxCost
	r := p.Run(ctx, j, func(context.Context, int, job.Job) ([]byte, error) {
		if n, err := p.Spent(); err != nil || n != maxCost {
			t.Fatal("incorrect reservation", n, err)
		}
		return nil, errors.New("compilation failed")
	})
	if r.Error == "" || r.Credits < p.Policy.Cost(j.Size(), time.Millisecond) || r.Credits > maxCost {
		t.Fatal(r)
	}
	if n, err := p.Spent(); err != nil || n != r.Credits {
		t.Fatal("incorrect settlement", n, err)
	}
}

func TestFilterReservation(t *testing.T) {
	p := testPool(t)
	p.Policy.Memory = 256
	kind := "nul-filter-v2:vendor:" + strings.Repeat("a", 64) + ":" + strings.Repeat("b", 64)
	limit := p.Policy.FilterLimit()
	if limit != 16<<20 {
		t.Fatal(limit)
	}
	run := func(size, output int) job.Result {
		j, err := job.StreamFilter(kind, size, output, strings.NewReader(""))
		if err != nil {
			t.Fatal(err)
		}
		return p.Run(context.Background(), j, func(context.Context, int, job.Job) ([]byte, error) {
			spent, err := p.Spent()
			if err != nil || spent != p.Policy.Cost(size+output, time.Duration(p.Policy.Seconds)*time.Second) {
				t.Fatal("missing reservation", spent, err)
			}
			return []byte("result"), nil
		})
	}
	if run(limit+1, 1).Error == "" || run(1, limit+1).Error == "" {
		t.Fatal("slot limit ignored")
	}
	p.Policy.Credits = p.Policy.Cost(limit, time.Duration(p.Policy.Seconds)*time.Second)
	if r := run(limit, limit); r.Error != ErrCredits.Error() || r.Credits != 0 {
		t.Fatal("missing output reservation", r)
	}
	p.Policy.Credits = 10000
	if r := run(limit, limit); r.Error != "" || r.Credits < p.Policy.Cost(limit+6, time.Millisecond) || r.Credits >= p.Policy.Cost(2*limit, time.Millisecond) {
		t.Fatal("unexpected charge", r)
	}
}

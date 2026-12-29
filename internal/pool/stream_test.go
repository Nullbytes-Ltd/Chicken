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

// Package pool implements local, owner-controlled admission and accounting.
// A CLI build and a long-running agent share the same slots and credit ledger.
package pool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

var (
	ErrBusy    = errors.New("host is busy or pool is full")
	ErrCredits = errors.New("insufficient pool credits for reservation")
)

type Policy struct {
	// Set only after validating the owner's separate approval. Never decoded from JSON.
	approvalDir string
	Mode        string `json:"mode,omitempty"`
	Slots       int    `json:"slots"`
	CPU         int    `json:"cpu_millis"`
	Memory      int    `json:"memory_mib"`
	Seconds     int    `json:"timeout_seconds"`
	Credits     int64  `json:"credits"`
	AllowBusy   bool   `json:"allow_busy"`
}

var Default = Policy{Mode: "strict", Slots: 1, CPU: 500, Memory: 768, Seconds: 45, Credits: 10000}

func (p Policy) Validate() error {
	if p.Mode == "trusted" {
		if err := checkApproval(p); err != nil {
			return err
		}
	} else if p.Mode != "" && p.Mode != "strict" {
		return errors.New("unknown isolation mode")
	}
	if p.Slots < 1 || p.Slots > 8 || p.CPU < 100*p.Slots || p.CPU > 8000 ||
		p.Memory < 256*p.Slots || p.Memory > 16384 || p.Seconds < 1 || p.Seconds > 300 ||
		p.Credits < 1 || p.Credits > 1e12 {
		return errors.New("invalid policy: check slots, CPU, memory, timeout and credits")
	}
	return nil
}

// Per-slot integer division rounds down, never above the pool ceiling.
func (p Policy) PerSlot() (int, int) { return p.CPU / p.Slots, p.Memory / p.Slots }

// Bound source scratch to 1/16 of a slot, even when busy-host checks
// are explicitly waived. The existing OS limits cover the whole compile.
func (p Policy) PreprocessedLimit() int {
	if p.Slots < 1 {
		return job.MaxInput
	}
	_, mib := p.PerSlot()
	return min(job.MaxPreprocessed, mib*((1<<20)/16))
}

// Each direction is limited to 1/16 of a slot. The receiving end also
// checks its own ceiling, independently of advertised limits.
func (p Policy) FilterLimit() int {
	if p.Slots < 1 {
		return 0
	}
	_, mib := p.PerSlot()
	return min(job.MaxFilter, mib*((1<<20)/16))
}

func (p Policy) CheckStream(j job.Job) error {
	if job.BinaryFilter(j.Kind) {
		if max(j.Size(), j.OutputLimit()) > p.FilterLimit() {
			return errors.New("signed filter exceeds slot budget")
		}
	} else if j.Streamed() && j.Size() > p.PreprocessedLimit() {
		return errors.New("preprocessed input exceeds slot budget")
	}
	return nil
}

func (p Policy) Cost(size int, elapsed time.Duration) int64 {
	cpu, mem := p.PerSlot()
	ms := min(max(elapsed.Milliseconds(), 1), int64(p.Seconds)*1000)
	// One dispatch, input in 64 KiB blocks, 100 ms of reserved core-time,
	// and one GiB-second of reserved memory, each rounded up independently.
	return 1 + (int64(size)+65535)/65536 + (ms*int64(cpu)+99999)/100000 + (ms*int64(mem)+1023999)/1024000
}

type Pool struct {
	Dir    string
	Policy Policy
}

func Init(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(Default, "", "  ")
	if err != nil {
		return err
	}
	// Exclusive creates protect the balance even if init is run twice.
	for _, file := range []struct {
		name string
		body []byte
	}{{"spent", []byte("0\n")}, {"host.json", append(b, '\n')}} {
		f, err := os.OpenFile(filepath.Join(dir, file.name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(file.body)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func readPolicy(dir string) (*Pool, error) {
	p := &Pool{Dir: dir}
	b, err := os.ReadFile(filepath.Join(dir, "host.json"))
	if err != nil {
		return nil, fmt.Errorf("read policy (run chicken init first): %w", err)
	}
	if err = job.Decode(b, &p.Policy); err != nil {
		return nil, err
	}
	if p.Policy.Mode == "" {
		p.Policy.Mode = "strict"
	}
	if err = p.Policy.Validate(); err != nil {
		return nil, err
	}
	return p, nil
}

func Open(dir string) (*Pool, error) {
	p, err := readPolicy(dir)
	if err == nil {
		loadApproval(p)
	}
	return p, err
}

type Execute func(context.Context, int, job.Job) ([]byte, error)

func (p *Pool) Run(ctx context.Context, j job.Job, exec Execute) (result job.Result) {
	if err := p.Policy.Validate(); err != nil {
		return job.Result{Error: err.Error()}
	}
	if err := j.Validate(true); err != nil {
		return job.Result{Error: err.Error()}
	}
	if err := p.Policy.CheckStream(j); err != nil {
		return job.Result{Error: err.Error()}
	}
	// Check pressure again during execution. An unavailable sensor fails closed.
	check := newProbe(p.Policy)
	if err := check(ctx); err != nil {
		return job.Result{Error: err.Error()}
	}
	slot, unlock, err := p.acquire()
	if err != nil {
		return job.Result{Error: err.Error()}
	}
	defer unlock()
	maxTime := time.Duration(p.Policy.Seconds) * time.Second
	reservedBytes := j.Size()
	if job.BinaryFilter(j.Kind) {
		reservedBytes += j.OutputLimit()
	}
	reserve := p.Policy.Cost(reservedBytes, maxTime)
	if _, err = p.adjust(reserve); err != nil {
		return job.Result{Error: err.Error()}
	}
	start := time.Now()
	run, cancel := context.WithTimeoutCause(ctx, maxTime+5*time.Second, errors.New("runner deadline exceeded"))
	defer cancel()
	monitored, stop := context.WithCancelCause(run)
	defer stop(nil)
	if !p.Policy.AllowBusy {
		go func() {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-monitored.Done():
					return
				case <-ticker.C:
					if err := check(monitored); err != nil {
						stop(err)
						return
					}
				}
			}
		}()
	}
	data, err := exec(monitored, slot, j)
	if monitored.Err() != nil {
		err = context.Cause(monitored)
	}
	chargedBytes := j.Size()
	if job.BinaryFilter(j.Kind) {
		chargedBytes += min(len(data), j.OutputLimit())
	}
	result.Credits = p.Policy.Cost(chargedBytes, time.Since(start))
	if _, e := p.adjust(result.Credits - reserve); e != nil {
		result.Credits = reserve
		result.Error = "credit settlement failed, check host ledger"
		return result
	}
	if err != nil {
		result.Error = err.Error()
		return result
	}
	if len(data) == 0 || len(data) > j.OutputLimit() {
		result.Error = "invalid artifact size"
		return result
	}
	result.Data = data
	return result
}

func (p *Pool) Spent() (int64, error) { return p.adjust(0) }

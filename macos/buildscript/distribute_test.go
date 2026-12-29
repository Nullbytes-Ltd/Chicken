package main

import (
	"context"
	"debug/macho"
	"encoding/binary"
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeObject(t *testing.T) {
	b := make([]byte, 40)
	cpu, other := macho.CpuArm64, macho.CpuAmd64
	if runtime.GOARCH == "amd64" {
		cpu, other = other, cpu
	}
	put := binary.LittleEndian.PutUint32
	put(b, macho.Magic64)
	put(b[4:], uint32(cpu))
	put(b[12:], uint32(macho.TypeObj))
	put(b[16:], 1)
	put(b[20:], 8)
	if !nativeObject(b) {
		t.Fatal("native object header rejected")
	}
	if nativeObject(b[:32]) || nativeObject([]byte("!<arch>\n")) {
		t.Fatal("truncated object or archive accepted")
	}
	put(b[16:], 2)
	if nativeObject(b) {
		t.Fatal("invalid Mach-O command count accepted")
	}
	put(b[16:], 1)
	put(b[4:], uint32(other))
	if nativeObject(b) {
		t.Fatal("wrong CPU accepted")
	}
	put(b[4:], uint32(cpu))
	put(b[12:], uint32(macho.TypeExec))
	if nativeObject(b) {
		t.Fatal("executable accepted")
	}
}

func TestNativeFanOut(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var seen [8]atomic.Int32
	started := make(chan struct{})
	var active, peak atomic.Int32
	err := compileUnits(ctx, len(seen), 2, func(ctx context.Context, i int) error {
		seen[i].Add(1)
		n := active.Add(1)
		defer active.Add(-1)
		if n > 2 {
			return errors.New("too many units")
		}
		if n == 2 && peak.CompareAndSwap(0, 2) {
			close(started)
		}
		select {
		case <-started:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	if err != nil || peak.Load() != 2 {
		t.Fatal(err)
	}
	for i := range seen {
		if seen[i].Load() != 1 {
			t.Fatalf("object %d compiled %d times", i, seen[i].Load())
		}
	}
}

func TestNativeFailureStopsArchive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	failure := errors.New("worker refused")
	started := make(chan struct{})
	var joined atomic.Bool
	err := compileUnits(ctx, 5, 2, func(ctx context.Context, i int) error {
		switch i {
		case 0:
			close(started)
			<-ctx.Done()
			joined.Store(true)
			return ctx.Err()
		case 1:
			select {
			case <-started:
				return failure
			case <-ctx.Done():
				return ctx.Err()
			}
		default:
			t.Error("scheduled work after cancellation")
			return nil
		}
	})
	if !errors.Is(err, failure) || !joined.Load() {
		t.Fatal(err, joined.Load())
	}
}

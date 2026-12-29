package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

func limits(name string, count int) ([]int64, error) {
	raw, err := os.ReadFile("/sys/fs/cgroup/" + name)
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(string(raw))
	if len(fields) != count {
		return nil, fmt.Errorf("unexpected %s", name)
	}
	var out []int64
	for _, s := range fields {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("missing finite %s", name)
		}
		out = append(out, n)
	}
	return out, nil
}

// Verify what the kernel actually applied before reading untrusted source.
// A runtime warning about unavailable controllers must never be enough.
func checkSandbox() error {
	if os.Geteuid() != 65534 || len(os.Args) != 3 {
		return errors.New("expected an isolated Chicken worker")
	}
	cpu, e1 := strconv.ParseInt(os.Args[1], 10, 32)
	mem, e2 := strconv.ParseInt(os.Args[2], 10, 32)
	if e1 != nil || e2 != nil || cpu <= 0 || mem <= 0 {
		return errors.New("bad limits")
	}
	c, err := limits("cpu.max", 2)
	if err != nil {
		return err
	}
	if c[1] == 0 || c[0]*1000 > cpu*c[1] {
		return errors.New("CPU quota not applied")
	}
	for k, v := range map[string]int64{"memory.max": mem << 20, "memory.swap.max": 16 << 20, "pids.max": 64} {
		x, err := limits(k, 1)
		if err != nil {
			return err
		}
		if x[0] > v {
			return fmt.Errorf("unsafe limit for %s", k)
		}
	}
	return syscall.Setpriority(syscall.PRIO_PROCESS, 0, 19)
}

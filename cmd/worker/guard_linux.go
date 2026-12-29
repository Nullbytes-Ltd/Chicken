package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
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
	if os.Geteuid() != 65534 || os.Getegid() != 65534 || !(len(os.Args) == 3 || len(os.Args) == 4 && os.Args[3] == "project") {
		return errors.New("expected an isolated Chicken worker")
	}
	status, err := os.ReadFile("/proc/thread-self/status")
	if err != nil {
		return err
	}
	if err = checkPrivileges(string(status)); err != nil {
		return err
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		return err
	}
	if err = checkNetwork(interfaces); err != nil {
		return err
	}
	if len(os.Args) == 3 {
		if _, err := os.Lstat(job.RelaySocket); !errors.Is(err, os.ErrNotExist) {
			return errors.New("project socket visible in compiler sandbox")
		}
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

func checkNetwork(interfaces []net.Interface) error {
	for _, iface := range interfaces {
		if iface.Flags&net.FlagLoopback == 0 {
			return errors.New("worker requires loopback-only networking")
		}
	}
	return nil
}

func checkPrivileges(status string) error {
	required := map[string]string{
		"CapEff:":     "0000000000000000",
		"CapPrm:":     "0000000000000000",
		"NoNewPrivs:": "1",
		"Seccomp:":    "2",
	}
	for _, line := range strings.Split(status, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && required[f[0]] == f[1] {
			delete(required, f[0])
		}
	}
	if len(required) != 0 {
		return errors.New("worker requires dropped capabilities, no-new-privileges and a seccomp filter")
	}
	return nil
}

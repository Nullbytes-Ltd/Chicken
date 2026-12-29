package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// Check actual denials in the inherited sandbox before reading any source.
// The host creates the canary outside the container and verifies it exists.
func checkSandbox() error {
	if os.Getuid() < 1 || os.Getuid() != os.Geteuid() || unix.Getpgrp() != os.Getpid() || len(os.Args) != 2 {
		return errors.New("expected a dedicated unprivileged XPC process group")
	}
	if f, err := os.Open(os.Getenv("CHICKEN_CANARY")); err == nil {
		f.Close()
		return errors.New("host canary accessible")
	} else if !os.IsPermission(err) {
		return fmt.Errorf("cannot verify sandbox read denial: %w", err)
	}
	if l, err := net.Listen("tcp4", "127.0.0.1:0"); err == nil {
		l.Close()
		return errors.New("sandbox allows TCP listeners")
	} else if !denied(err) {
		return fmt.Errorf("sandbox listener check: %w", err)
	}
	if c, err := net.DialTimeout("tcp4", "127.0.0.1:1", time.Second); err == nil {
		c.Close()
		return errors.New("sandbox permits outbound TCP")
	} else if !denied(err) {
		return fmt.Errorf("sandbox outbound check: %w", err)
	}
	cpu, err := strconv.ParseUint(os.Getenv("CHICKEN_CPU_SECONDS"), 10, 64)
	if err != nil || cpu < 1 || cpu > 2400 {
		return errors.New("invalid CPU budget")
	}
	for resource, limit := range map[int]uint64{unix.RLIMIT_CPU: cpu, unix.RLIMIT_CORE: 0, unix.RLIMIT_NOFILE: 512, unix.RLIMIT_FSIZE: 128 << 20} {
		var r unix.Rlimit
		if err := unix.Getrlimit(resource, &r); err != nil {
			return err
		}
		limit = min(limit, r.Max)
		if err := unix.Setrlimit(resource, &unix.Rlimit{Cur: limit, Max: limit}); err != nil {
			return fmt.Errorf("setrlimit %d: %w", resource, err)
		}
	}
	if err := unix.Setpriority(unix.PRIO_PROCESS, 0, 15); err != nil {
		return fmt.Errorf("background priority: %w", err)
	}
	if err := os.Unsetenv("CHICKEN_CANARY"); err != nil {
		return err
	}
	if os.Args[1] == "project" {
		return sendRelay()
	}
	return nil
}

func denied(err error) bool { return errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM) }

// Transfer a single bound Unix listener to the host before loading project
// code. No network entitlement or host filesystem exception is needed.
func sendRelay() error {
	defer unix.Close(3)
	path := filepath.Join(scratchDir(), "r")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return fmt.Errorf("bind project relay: %w", err)
	}
	defer l.Close()
	l.SetUnlinkOnClose(false)
	f, err := l.File()
	if err != nil {
		return err
	}
	defer f.Close()
	return unix.Sendmsg(3, []byte{1}, unix.UnixRights(int(f.Fd())), nil, 0)
}

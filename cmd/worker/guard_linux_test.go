package main

import (
	"net"
	"strings"
	"testing"
)

func TestNetwork(t *testing.T) {
	lo := net.Interface{Name: "lo", Flags: net.FlagLoopback | net.FlagUp}
	if err := checkNetwork([]net.Interface{lo}); err != nil {
		t.Fatal(err)
	}
	if checkNetwork([]net.Interface{lo, {Name: "eth0"}}) == nil {
		t.Fatal("accepted additional interface")
	}
}

func TestPrivileges(t *testing.T) {
	const status = "CapEff:\t0000000000000000\nCapPrm:\t0000000000000000\nNoNewPrivs:\t1\nSeccomp:\t2\n"
	if err := checkPrivileges(status); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"", strings.Replace(status, "0000", "0010", 1), strings.Replace(status, "Privs:\t1", "Privs:\t0", 1), strings.Replace(status, "Seccomp:\t2", "Seccomp:\t0", 1)} {
		if checkPrivileges(s) == nil {
			t.Error("accepted missing worker restrictions")
		}
	}
}

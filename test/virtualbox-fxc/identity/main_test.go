package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"os"
	"testing"
	"time"
)

func TestLocalPair(t *testing.T) {
	const worker = "10.44.0.10"
	t.Setenv("CHICKEN_FXC_WORKER_IPV4", worker)
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	guest := now.Add(-10 * time.Hour)
	if err := issue(hex.EncodeToString(pub), guest, now); err != nil {
		t.Fatal(err)
	}
	load := func(name string) *x509.Certificate {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		p, _ := pem.Decode(b)
		c, err := x509.ParseCertificate(p.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	roots := x509.NewCertPool()
	roots.AddCert(load("ca.pem"))
	client, server := load("initiator.pem"), load("worker.pem")
	if !pub.Equal(client.PublicKey) {
		t.Fatal("wrong initiator key")
	}
	for _, tc := range []struct {
		cert  *x509.Certificate
		clock time.Time
		ip    string
		usage x509.ExtKeyUsage
		ok    bool
	}{
		{server, guest, worker, x509.ExtKeyUsageServerAuth, true},
		{server, guest, "10.44.0.11", x509.ExtKeyUsageServerAuth, false},
		{server, guest, "", x509.ExtKeyUsageClientAuth, false},
		{server, guest.Add(31 * time.Minute), worker, x509.ExtKeyUsageServerAuth, false},
		{client, now, "", x509.ExtKeyUsageClientAuth, true},
		{client, now, "", x509.ExtKeyUsageServerAuth, false},
		{client, now.Add(31 * time.Minute), "", x509.ExtKeyUsageClientAuth, false},
	} {
		_, err := tc.cert.Verify(x509.VerifyOptions{Roots: roots, CurrentTime: tc.clock, DNSName: tc.ip, KeyUsages: []x509.ExtKeyUsage{tc.usage}})
		if (err == nil) != tc.ok {
			t.Errorf("unexpected verification for %s / %s / %d at %v: %v", tc.cert.Subject, tc.ip, tc.usage, tc.clock, err)
		}
	}
	if _, err := key("worker.key"); !os.IsExist(err) {
		t.Fatal("overwrote a worker key")
	}
	if files, err := os.ReadDir("."); err != nil || len(files) != 4 {
		t.Fatal("expected only three certificates and one key", files, err)
	}
}

func TestInvalidRequests(t *testing.T) {
	t.Setenv("CHICKEN_FXC_WORKER_IPV4", "10.44.0.10")
	for _, args := range [][]string{nil, {"other"}, {"worker", "00", "1900000000"}, {"worker", "00", "0"}} {
		if run(args) == nil {
			t.Error("accepted invalid request", args)
		}
	}
}

func TestRejectInvalidWorkerAddress(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)
	for _, invalid := range []string{"", "127.0.0.1", "0.0.0.0", "203.0.113.1", "fc00::1", "10.2.3.4/24"} {
		t.Setenv("CHICKEN_FXC_WORKER_IPV4", invalid)
		if err := issue(hex.EncodeToString(pub), time.Now(), time.Now()); err == nil {
			t.Errorf("accepted invalid worker %q", invalid)
		}
	}
	if files, err := os.ReadDir("."); err != nil || len(files) != 0 {
		t.Fatal("invalid address produced identity material", err)
	}
}

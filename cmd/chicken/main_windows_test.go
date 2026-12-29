package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Run with a disposable, initialized APPDATA and a staged SDK. The agent
// and client share the user's actual pool. No production identities are used.
func TestWindowsAgentAndInitiator(t *testing.T) {
	if os.Getenv("CHICKEN_TEST_CLI") != "1" {
		t.Skip("requires disposable native Windows profile")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	tmp := t.TempDir()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	cert, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, kind string, data []byte) string {
		path := filepath.Join(tmp, name)
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	ca := write("test.pem", "CERTIFICATE", cert)
	tls := []string{"-ca", ca, "-cert", ca, "-key", write("test.key", "EC PRIVATE KEY", raw)}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	done := make(chan error, 1)
	go func() { done <- run(ctx, append([]string{"agent", "-listen", addr}, tls...)) }()
	for {
		select {
		case err := <-done:
			t.Fatal("agent ended early:", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(150 * time.Millisecond):
		}
		if conn, e := net.DialTimeout("tcp", addr, 150*time.Millisecond); e == nil {
			conn.Close()
			break
		}
	}
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	out := filepath.Join(tmp, "answer.exe")
	args := append([]string{"build", "-workers", "https://" + addr, "-o", out}, tls...)
	args = append(args, "../../examples/cpp/main.cpp", "../../examples/cpp/answer.cpp")
	if err = run(ctx, args); err != nil {
		t.Fatal(err)
	}
	// Only the trusted, checked-in example with our own loopback worker.
	got, err := exec.CommandContext(ctx, out).Output()
	if err != nil || (string(got) != "42\n" && string(got) != "42\r\n") {
		t.Fatalf("expected 42, got %q (%v)", got, err)
	}
}

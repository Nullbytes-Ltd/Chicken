package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	agent := append([]string{"agent", "-listen", addr}, tls...)
	filter := os.Getenv("CHICKEN_TEST_FILTER_CLI") == "1"
	if filter {
		agent = append(agent, "-allow-nul-filter", "signed-sort", "-allow-nul-filter", "signed-files", "-allow-nul-filter", "signed-indexed")
	}
	go func() { done <- run(ctx, agent) }()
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
	if !filter {
		return
	}
	// This part needs a native-NUL test host with two slots. The project
	// holds one while the same host's loopback agent reserves the other.
	root := filepath.Join(tmp, "project")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	rows := strings.Repeat(strings.Repeat("a", 1022)+"\r\n", 9215)
	last := strings.Repeat("z", 1022) + "\r\n"
	expected := fmt.Sprintf("%x", sha256.Sum256([]byte(last+rows)))
	for name, data := range map[string]string{
		"input":       "z\r\na\r\n",
		"large input": rows + last,
		"main.c":      "int main(void){return 0;}",
		"CMakeLists.txt": `cmake_minimum_required(VERSION 3.24)
project(filter LANGUAGES C)
execute_process(COMMAND signed-sort INPUT_FILE input OUTPUT_VARIABLE out
                OUTPUT_STRIP_TRAILING_WHITESPACE RESULT_VARIABLE status)
if(NOT status STREQUAL "0" OR NOT out STREQUAL "a\nz")
  message(FATAL_ERROR "filter output mismatch")
endif()
execute_process(COMMAND signed-files /R "large input" /O "large output" COMMAND_ERROR_IS_FATAL ANY)
file(SIZE "large output" length)
file(SHA256 "large output" digest)
if(NOT length EQUAL 9437184 OR NOT digest STREQUAL EXPECTED)
  message(FATAL_ERROR "large signed filter output mismatch")
endif()
execute_process(COMMAND signed-indexed /R "large input" /O "indexed output" COMMAND_ERROR_IS_FATAL ANY)
file(SHA256 "indexed output" indexed)
if(NOT indexed STREQUAL EXPECTED)
  message(FATAL_ERROR "indexed signed filter output mismatch")
endif()
add_executable(filtered main.c)
`,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(tmp, "filtered.exe")
	args = append([]string{"cmake", "-offline", "-D", "EXPECTED=" + expected,
		"-nul-filter", "signed-sort=https://" + addr, "-nul-filter", "signed-files=https://" + addr,
		"-nul-filter", "signed-indexed=https://" + addr, "-o", target}, tls...)
	if err := run(ctx, append(args, root)); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(target); err != nil || !strings.HasPrefix(string(data), "MZ") {
		t.Fatal("expected locally linked Windows artifact", err)
	}
}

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
func startWindowsAgent(t *testing.T, filters ...string) (context.Context, string, []string) {
	t.Helper()
	if os.Getenv("CHICKEN_TEST_CLI") != "1" {
		t.Skip("requires disposable native Windows profile")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	t.Cleanup(cancel)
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
	for _, alias := range filters {
		agent = append(agent, "-allow-nul-filter", alias)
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
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return ctx, addr, tls
}

func TestWindowsAgentAndInitiator(t *testing.T) {
	var filters []string
	if os.Getenv("CHICKEN_TEST_FILTER_CLI") == "1" {
		filters = []string{"signed-sort", "signed-files", "signed-indexed"}
	}
	ctx, addr, tls := startWindowsAgent(t, filters...)
	tmp := t.TempDir()
	out := filepath.Join(tmp, "answer.exe")
	args := append([]string{"build", "-workers", "https://" + addr, "-o", out}, tls...)
	args = append(args, "../../examples/cpp/main.cpp", "../../examples/cpp/answer.cpp")
	if err := run(ctx, args); err != nil {
		t.Fatal(err)
	}
	// Only the trusted, checked-in example with our own loopback worker.
	got, err := exec.CommandContext(ctx, out).Output()
	if err != nil || (string(got) != "42\n" && string(got) != "42\r\n") {
		t.Fatalf("expected 42, got %q (%v)", got, err)
	}
	if len(filters) == 0 {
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

// Use a real signed tool, a real agent, and a single 2x2 filter operation.
// The local CMake job holds one slot while the agent reserves another.
func TestWindowsSignedFXC(t *testing.T) {
	if os.Getenv("CHICKEN_TEST_FXC") != "1" || os.Getenv("CHICKEN_TEST_FILTER_CLI") != "1" {
		t.Skip("requires staged FXC and an approved native-NUL loopback worker")
	}
	ctx, addr, tls := startWindowsAgent(t, "signed-fxc")
	runFXCProject(t, ctx, "native", "https://"+addr, tls)
}

func runFXCProject(t *testing.T, ctx context.Context, expectedNUL, peer string, tls []string) {
	t.Helper()
	requireSignedFXC(t)
	probe, err := os.ReadFile(filepath.Join("..", "..", "test", "windows-fxc-nul.cmake"))
	if err != nil {
		t.Fatal(err)
	}
	// A stale bytecode file from a previous invocation must never pass.
	var metadata [13]byte
	metadata[1] = 0xff
	if _, err := rand.Read(metadata[2:]); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for name, data := range map[string]string{
		"pixel shader.hlsl":     "float4 main(): SV_Target { return float4(0.125,0.25,0.5,1.0); }",
		"metadata.bin":          string(metadata[:]),
		"windows-fxc-nul.cmake": string(probe),
		"main.c":                "int main(void){return 0;}",
		"CMakeLists.txt": `cmake_minimum_required(VERSION 3.25)
project(shader LANGUAGES C)
include(windows-fxc-nul.cmake)
set(object "pixel shader.cso")
set(listing "pixel shader.asm")
file(WRITE "${object}" "old bytecode")
file(WRITE "${listing}" "old listing")
set(files /E main /Fo "${object}" /Fc "${listing}" /setprivate metadata.bin "pixel shader.hlsl")

# A different shader model is valid FXC syntax but outside the approved profile.
execute_process(COMMAND signed-fxc /nologo /T ps_4_0 ${files} RESULT_VARIABLE status ERROR_VARIABLE message)
file(READ "${object}" before_object)
file(READ "${listing}" before_listing)
if(status STREQUAL "0" OR NOT message MATCHES "approved filter template" OR
   NOT before_object STREQUAL "old bytecode" OR NOT before_listing STREQUAL "old listing")
  message(FATAL_ERROR "unapproved FXC invocation was not rejected cleanly")
endif()

execute_process(COMMAND signed-fxc /nologo /T ps_5_0 ${files} COMMAND_ERROR_IS_FATAL ANY)
file(READ metadata.bin metadata HEX)
file(READ "${object}" bytecode HEX)
file(READ "${listing}" assembly)
# DXBC magic and the PRIV chunk containing the exact 13-byte binary input.
if(NOT bytecode MATCHES "^44584243" OR NOT bytecode MATCHES "505249560d000000${metadata}")
  message(FATAL_ERROR "missing shader bytecode or corrupt private data")
endif()
if(NOT assembly MATCHES "ps_5_0" OR NOT assembly MATCHES "SV_Target" OR
   NOT assembly MATCHES "0[.]125000, *0[.]250000, *0[.]500000, *1[.]000000")
  message(FATAL_ERROR "disassembly does not match the pixel shader")
endif()
add_executable(filtered main.c)
`,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(t.TempDir(), "filtered.exe")
	args := append([]string{"cmake", "-offline", "-workers", "local", "-D", "EXPECTED_NUL=" + expectedNUL,
		"-nul-filter", "signed-fxc=" + peer, "-o", target}, tls...)
	// Use the CLI built by scripts/windows.ps1 and check its actual charges.
	// No command, credential or endpoint is supplied by the project.
	cli := filepath.Join("..", "..", "bin", "chicken.exe")
	log, err := exec.CommandContext(ctx, cli, append(args, root)...).CombinedOutput()
	if err != nil {
		t.Fatalf("FXC project failed: %v\n%s", err, log)
	}
	if err := checkFXCCharges(string(log), peer); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	t.Logf("%s", log)
	if data, err := os.ReadFile(target); err != nil || !strings.HasPrefix(string(data), "MZ") {
		t.Fatal("expected locally linked Windows artifact", err)
	}
}

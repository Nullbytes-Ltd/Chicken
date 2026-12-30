package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/winfilter"
)

// For manual tests the owner starts an agent on a different Windows machine.
// Only absence of the opt-in variable skips this test. Never substitute the
// loopback agent, simulated runner or a local tool when setup is incomplete.
func TestWindowsSignedFXCTwoHosts(t *testing.T) {
	if role, ci := os.LookupEnv("CHICKEN_FXC_CI_ROLE"); ci {
		runFXCRunner(t, role)
		return
	}
	peer, enabled := os.LookupEnv("CHICKEN_TEST_FXC_PEER")
	if !enabled {
		t.Skip("set CHICKEN_TEST_FXC_PEER for the two-machine test")
	}
	if os.Getenv("CHICKEN_TEST_CLI") != "1" {
		t.Fatal("set CHICKEN_TEST_CLI=1 with a disposable initialized profile")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	runFXCInitiator(t, ctx, peer, nil)
}

func runFXCInitiator(t *testing.T, ctx context.Context, peer string, marker *[13]byte) {
	t.Helper()
	local, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	if err := checkFXCPeer(peer, local); err != nil {
		t.Fatal(err)
	}
	// Fail before dialing, even on a native machine with a working agent.
	// The project independently checks actual device denial in its own LPAC.
	cli := filepath.Join("..", "..", "bin", "chicken.exe")
	raw, err := exec.CommandContext(ctx, cli, "capabilities").Output()
	if err != nil {
		t.Fatalf("probe the installed Windows SDK with chicken capabilities: %v", err)
	}
	var caps job.Capabilities
	if err := job.Decode(raw, &caps); err != nil {
		t.Fatal(err)
	}
	if err := caps.Check(caps.Image, job.CMake); err != nil {
		t.Fatal(err)
	}
	if caps.Backend != "windows-lpac" || caps.Memory != "job-commit" || caps.WindowsNUL != "private" {
		t.Fatalf("requires a Strict Windows LPAC initiator with private NUL, got %s %s %q", caps.Backend, caps.Mode, caps.WindowsNUL)
	}
	var tls []string
	for _, flag := range []string{"ca", "cert", "key"} {
		name := "CHICKEN_TEST_FXC_" + strings.ToUpper(flag)
		path := os.Getenv(name)
		if !filepath.IsAbs(path) || strings.HasPrefix(filepath.ToSlash(path), "//") {
			t.Fatalf("set %s to an absolute local file path", name)
		}
		tls = append(tls, "-"+flag, path)
	}
	if marker != nil {
		wait, cancel := context.WithTimeout(ctx, 6*time.Minute)
		defer cancel()
		if err := waitFXCListener(wait, strings.TrimPrefix(peer, "https://")); err != nil {
			t.Fatal("approved FXC worker unavailable", err)
		}
	}
	runFXCProject(t, ctx, "private", peer, tls, marker)
}

// Match the exact executable and 2x2 argument pins from windows-fxc.ps1.
// The production client requires the peer to offer this same operation
// and SDK under Strict native-NUL LPAC before uploading any file data.
func requireSignedFXC(t *testing.T) string {
	t.Helper()
	home, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	kind, tool, err := winfilter.Open(filepath.Join(home, "chicken", "toolchains", "native"), "signed-fxc")
	if err != nil {
		t.Fatal(err)
	}
	tool.Close()
	const expected = "nul-filter-v3:signed-fxc:" +
		"a5cc32564a657c19244e406a0648f0ed952472eabd3b0ca27b12b9c817f81f64:" +
		"fe7b485b3d4854ac3c509d159385a6e706d2a1364302de0ecd0e42afdb65f6e9:2x2"
	if kind != expected {
		t.Fatal("expected the signed-fxc registration from test/windows-fxc.ps1")
	}
	return kind
}

// A literal private address avoids DNS aliases or a second resolution
// selecting this machine. The server certificate must cover that IP.
func checkFXCPeer(peer string, local []net.Addr) error {
	return checkFXCAddress(peer, local, false)
}

func checkFXCAddress(peer string, local []net.Addr, worker bool) error {
	address, ok := strings.CutPrefix(peer, "https://")
	ap, err := netip.ParseAddrPort(address)
	if !ok || err != nil || ap.Port() == 0 || !ap.Addr().IsPrivate() || ap.Addr().Zone() != "" ||
		ap.Addr().Is4In6() || len(local) == 0 {
		return errors.New("use https://PRIVATE-IP:PORT for the FXC worker")
	}
	found := false
	for _, addr := range local {
		n, ok := addr.(*net.IPNet)
		if !ok {
			return errors.New("cannot establish local interface address")
		}
		if n.IP.Equal(net.IP(ap.Addr().AsSlice())) {
			found = true
		}
	}
	if found != worker {
		return errors.New("FXC address must be local to the worker and remote to the initiator")
	}
	return nil
}

func checkFXCCharges(log, peer string) error {
	filter := regexp.MustCompile(`^filter signed-fxc on ` + regexp.QuoteMeta(peer) + ` \| [1-9][0-9]* credits$`)
	project := regexp.MustCompile(`^local +cmake project +[1-9][0-9]* credits$`)
	var remoteJobs, localJobs int
	for _, line := range strings.Split(log, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case filter.MatchString(line):
			remoteJobs++
		case project.MatchString(line):
			localJobs++
		case strings.HasPrefix(line, "filter ") || strings.HasSuffix(line, " credits"):
			return errors.New("unexpected FXC project charge")
		}
	}
	if remoteJobs != 1 || localJobs != 1 {
		return fmt.Errorf("expected one remote FXC and one local CMake charge, got %d and %d", remoteJobs, localJobs)
	}
	return nil
}

func TestWindowsFXCPeerSelection(t *testing.T) {
	local := []net.Addr{&net.IPNet{IP: net.ParseIP("10.2.0.4")}, &net.IPNet{IP: net.ParseIP("fd00::4")}}
	if checkFXCAddress("https://10.2.0.4:7443", local, true) != nil ||
		checkFXCAddress("https://10.2.0.5:7443", local, true) == nil ||
		checkFXCAddress("https://0.0.0.0:7443", local, true) == nil {
		t.Fatal("worker must bind its own specific private address")
	}
	for _, peer := range []string{"https://10.2.0.5:7443", "https://[fd00::5]:7443"} {
		if err := checkFXCPeer(peer, local); err != nil {
			t.Fatal(peer, err)
		}
	}
	for _, peer := range []string{
		"", "http://10.2.0.5:7443", "https://localhost:7443", "https://127.0.0.1:7443",
		"https://[::1]:7443", "https://10.2.0.4:7443", "https://[fd00::4]:7443",
		"https://[::ffff:10.2.0.4]:7443", "https://0.0.0.0:7443", "https://192.0.2.1:7443",
		"https://10.2.0.5:0", "https://user@10.2.0.5:7443", "https://10.2.0.5:7443/path",
	} {
		if checkFXCPeer(peer, local) == nil {
			t.Errorf("accepted %q as a separate FXC peer", peer)
		}
	}
}

func TestWindowsFXCDispatchEvidence(t *testing.T) {
	const peer = "https://10.2.0.5:7443"
	const filter = "filter signed-fxc on " + peer + " | 4 credits\r\n"
	const project = "local  cmake project  13 credits\r\n"
	if err := checkFXCCharges(filter+project, peer); err != nil {
		t.Fatal(err)
	}
	for _, log := range []string{project, filter, filter + filter + project, filter + project + project,
		strings.Replace(filter, peer, "https://10.2.0.6:7443", 1) + project,
		strings.Replace(filter, "4 credits", "0 credits", 1) + project,
		strings.Replace(filter, "signed-fxc", "signed-sort", 1) + project} {
		if checkFXCCharges(log, peer) == nil {
			t.Errorf("accepted incorrect dispatch log %q", log)
		}
	}
}

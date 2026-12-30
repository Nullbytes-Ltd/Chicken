// The project-only command processor handles literal null redirects before
// delegating to Windows' own cmd.exe inside the same LPAC and Job Object.
// The broker never parses commands.
package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/winbatch"
)

type streams struct{ stdin, stdout, stderr bool }

// Work from the original command line. Re-joining argv changes cmd escaping.
// Accept a simple /C command and a suffix made entirely of null redirects.
// Shell syntax, interpolation, quoting inside commands and other destinations
// must be interpreted entirely by cmd, never partially by Chicken.
var invocation = regexp.MustCompile(`(?i)^(?:"[^"]+"|[^" \t]+)[ \t]+(?:(?:/d|/s|/q|/[ve]:(?:on|off))[ \t]+)*/c[ \t]+`)
var redirect = regexp.MustCompile(`(?i)^([012]?)(>>?|<)[ \t]*(nul:?|&1)(?:[ \t]+|$)`)

func splitNull(raw string) (string, streams) {
	prefix := invocation.FindString(raw)
	if prefix == "" {
		return raw, streams{}
	}
	body := strings.TrimRight(raw[len(prefix):], " \t")
	quoted := len(body) > 1 && body[0] == '"' && body[len(body)-1] == '"'
	if quoted {
		body = body[1 : len(body)-1]
	}
	i := strings.IndexAny(body, "<>")
	if i <= 0 || strings.ContainsAny(body[:i], "\"^%!\r\n&|()") {
		return raw, streams{}
	}
	if body[i-1] >= '0' && body[i-1] <= '9' {
		if i < 2 || !strings.ContainsAny(body[i-2:i-1], " \t") {
			return raw, streams{}
		}
		i--
	}
	command := body[:i]
	if strings.TrimSpace(command) == "" {
		return raw, streams{}
	}
	var null streams
	for rest := body[i:]; rest != ""; {
		m := redirect.FindStringSubmatch(rest)
		if m == nil {
			return raw, streams{}
		}
		switch {
		case m[3] == "&1":
			if m[1] != "2" || m[2] != ">" || !null.stdout || null.stderr {
				return raw, streams{}
			}
			null.stderr = true
		case m[2] == "<" && (m[1] == "" || m[1] == "0") && !null.stdin:
			null.stdin = true
		case m[2] != "<" && (m[1] == "" || m[1] == "1") && !null.stdout:
			null.stdout = true
		case m[2] != "<" && m[1] == "2" && !null.stderr:
			null.stderr = true
		default:
			return raw, streams{}
		}
		rest = rest[len(m[0]):]
	}
	if quoted {
		command = `"` + command + `"`
	}
	return prefix + command, null
}

// Preserve the raw command including cmd's outer /S /C quotation pair.
func projectCommand(raw, pipe string) (string, streams, error) {
	raw, null := splitNull(raw)
	prefix := invocation.FindString(raw)
	if prefix == "" {
		return raw, null, nil
	}
	i, j := len(prefix), len(strings.TrimRight(raw, " \t"))
	if j > i+1 && raw[i] == '"' && raw[j-1] == '"' {
		i++
		j--
	}
	if j <= i {
		return raw, streams{}, nil
	}
	body, err := winbatch.Rewrite(raw[i:j], pipe, os.Getenv("CHICKEN_SDK"), 8191-len(raw))
	if err != nil {
		return "", streams{}, err
	}
	return raw[:i] + body + raw[j:], null, nil
}

func run() error {
	var container, n uint32
	const tokenIsAppContainer = 29
	err := windows.GetTokenInformation(windows.GetCurrentProcessToken(), tokenIsAppContainer, (*byte)(unsafe.Pointer(&container)), 4, &n)
	if err != nil || container != 1 {
		return fmt.Errorf("project shell requires AppContainer")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	copies := batchCopies{root: filepath.Clean(os.Getenv("CHICKEN_SCRATCH")), pipe: os.Getenv("CHICKEN_NUL"),
		sdk: os.Getenv("CHICKEN_SDK"), remaining: job.MaxProject, names: make(map[string]string)}
	defer copies.close()
	if strings.EqualFold(filepath.Base(self), "chicken-prepare-batch.exe") {
		return copies.prepare(os.Args[1:])
	}
	if !strings.EqualFold(filepath.Base(self), "cmd.exe") {
		return runTool(self)
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	exe := filepath.Join(system, "cmd.exe")
	raw, null, err := projectCommand(windows.UTF16PtrToString(windows.GetCommandLine()), copies.pipe)
	if err != nil {
		return err
	}
	raw, err = copies.command(raw)
	if err != nil {
		return err
	}
	cmd := exec.Command(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: raw}
	cmd.Env = append(os.Environ(), "ComSpec="+exe)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if null.stdin {
		cmd.Stdin = strings.NewReader("")
	}
	if null.stdout {
		cmd.Stdout = io.Discard
	}
	if null.stderr {
		cmd.Stderr = io.Discard
	}
	return cmd.Run()
}

func main() {
	if err := run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "Chicken project shell:", err)
		os.Exit(1)
	}
}

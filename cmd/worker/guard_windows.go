package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/winbatch"
	"github.com/Nullbytes-Ltd/Chicken/internal/winfilter"
)

func checkSandbox() error {
	// Windows rewrites the profile variables when creating an AppContainer.
	// Use only the kernel-selected working directory supplied by our broker.
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	for _, name := range []string{"TEMP", "TMP", "LOCALAPPDATA", "APPDATA", "HOME", "USERPROFILE"} {
		if err := os.Setenv(name, dir); err != nil {
			return err
		}
	}
	{
		const kind = 29
		var value, n uint32
		err := windows.GetTokenInformation(windows.GetCurrentProcessToken(), kind, (*byte)(unsafe.Pointer(&value)), 4, &n)
		if err != nil || value != 1 {
			return fmt.Errorf("strict LPAC required (class %d: %v)", kind, err)
		}
	}
	if _, err := os.ReadFile(".ordinary-container"); !os.IsPermission(err) {
		return fmt.Errorf("LPAC read restriction not applied (%v)", err)
	}
	var member uint32
	ok, _, err := windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob").Call(uintptr(windows.CurrentProcess()), 0, uintptr(unsafe.Pointer(&member)))
	if ok == 0 || member != 1 {
		return fmt.Errorf("missing Windows job: %v", err)
	}
	f, err := os.CreateTemp(".", "probe-")
	if err != nil {
		return fmt.Errorf("workspace unavailable: %w", err)
	}
	f.Close()
	// The parent removes the complete directory after all processes exit.
	if f, err = os.CreateTemp(filepath.Join(os.Getenv("CHICKEN_SDK"), "bin"), "probe-"); err == nil {
		f.Close()
		os.Remove(f.Name())
		return fmt.Errorf("toolchain is writable")
	}
	if !os.IsPermission(err) {
		return fmt.Errorf("cannot verify SDK permissions: %w", err)
	}
	probe := len(os.Args) == 2 && os.Args[1] == "--probe"
	if len(os.Args) == 3 && os.Args[1] == "--nul-filter" {
		if os.Getenv("CHICKEN_PIPE") != "" || !winbatch.NativeNUL() {
			return fmt.Errorf("signed filter requires offline LPAC with native NUL")
		}
		return nil
	}
	if probe || os.Getenv("CHICKEN_PIPE") != "" {
		// Establish this under the actual project token before reading input.
		// The signed system shell must work without the SDK command processor.
		mode := "private"
		if winbatch.NativeNUL() && systemRedirects() {
			mode = "native"
		}
		if err := os.Setenv("CHICKEN_WINDOWS_NUL", mode); err != nil {
			return err
		}
		if err := startNullPipe(); err != nil {
			// A host without private streams can still compile single units.
			if probe {
				return nil
			}
			return fmt.Errorf("private null streams: %w", err)
		}
	}
	return nil
}

func runFilter(j job.Job) error {
	name, _, _ := job.NULFilter(j.Kind)
	kind, f, err := winfilter.Open(os.Getenv("CHICKEN_SDK"), name)
	if err != nil {
		return err
	}
	defer f.Close()
	if kind != j.Kind {
		return fmt.Errorf("signed filter pin changed")
	}
	if count, _ := job.FilterCounts(kind); count > 0 {
		return runFilterSet(j, f, os.Stdout)
	}
	if job.BinaryFilter(kind) {
		return runFileFilter(j, f)
	}
	cmd := exec.Command(f.Name())
	cmd.Stdin = bytes.NewReader(j.Input.Data)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// Finish the fixed-size transfer before the tool can observe any bytes.
// Only this fresh LPAC scratch directory contains the two working files.
func runFileFilter(j job.Job, tool *winfilter.Tool) error {
	const input, output = "input.bin", "output.bin"
	tmp, err := os.OpenFile(input, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	err = j.CopySource(tmp)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	src, err := winfilter.ReadRegular(input)
	if err != nil {
		return err
	}
	defer src.Close()
	useInput, useOutput := false, false
	args := append([]string(nil), tool.Args...)
	for i, token := range args {
		switch token {
		case "{input}":
			args[i], useInput = input, true
		case "{output}":
			args[i], useOutput = output, true
		}
	}
	cmd := exec.Command(tool.Name(), args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = src, os.Stdout, os.Stderr
	if useInput {
		cmd.Stdin = os.Stdin
	} // the job pipe is at EOF
	if useOutput {
		cmd.Stdout = os.Stderr
	}
	if err := cmd.Run(); err != nil {
		return err
	}
	if !useOutput {
		return nil
	}
	result, err := winfilter.ReadRegular(output)
	if err != nil {
		return err
	}
	defer result.Close()
	info, err := result.Stat()
	if err != nil || info.Size() < 1 || info.Size() > int64(j.OutputLimit()) {
		return fmt.Errorf("invalid signed filter output size (limit %d)", j.OutputLimit())
	}
	_, err = io.CopyN(os.Stdout, result, info.Size())
	return err
}

func systemRedirects() bool {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return false
	}
	shell := exec.Command(filepath.Join(system, "cmd.exe"), "/d", "/c", "type NUL >NUL && echo discard <NUL >>NUL 2>&1 && echo ready")
	shell.Stdin = strings.NewReader("")
	out, err := shell.CombinedOutput()
	return err == nil && strings.TrimSpace(string(out)) == "ready"
}

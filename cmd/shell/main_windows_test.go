package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const pipe = `\\.\pipe\LOCAL\ck-0123456789abcdef0123456789abcdef`

func TestUnmodifiedToolSettings(t *testing.T) {
	dir := t.TempDir()
	set := func(s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "stream.txt"), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if env, err := toolEnvironment(dir, pipe); env != nil || err != nil {
		t.Fatalf("old SDK setting: %v", err)
	}
	set("native")
	t.Setenv("CHICKEN_WINDOWS_NUL", "private")
	if _, err := toolEnvironment(dir, pipe); err == nil {
		t.Fatal("native-only tool accepted private streams")
	}
	set("env=VENDOR_TEST_NULL_PATH")
	env, err := toolEnvironment(dir, pipe)
	if err != nil || !slices.Contains(env, "VENDOR_TEST_NULL_PATH="+pipe) {
		t.Fatalf("missing private stream: %v", err)
	}
	if _, err := toolEnvironment(dir, "C:\\bad"); err == nil {
		t.Fatal("unvalidated pipe")
	}
	t.Setenv("VENDOR_TEST_NULL_PATH", "explicit")
	if env, err := toolEnvironment(dir, pipe); env != nil || err != nil {
		t.Fatalf("overwrote user setting: %v", err)
	}
	set("env=BAD=NAME")
	if _, err := toolEnvironment(dir, pipe); err == nil {
		t.Fatal("invalid environment variable")
	}
}

func TestCompoundCommand(t *testing.T) {
	t.Setenv("CHICKEN_SDK", "X:\\")
	raw := `"X:\shell\cmd.exe" /v:on /s /d /c "(echo ^>NUL & tool >NUL) && echo !v!"`
	want := `"X:\shell\cmd.exe" /v:on /s /d /c "(echo ^>NUL & tool >` + pipe + `) && echo !v!"`
	got, null, err := projectCommand(raw, pipe)
	if got != want || err != nil || null != (streams{}) {
		t.Fatalf("%q, %+v, %v", got, null, err)
	}
	if _, _, err = projectCommand(raw, pipe+" & bad"); err == nil {
		t.Fatal("untrusted endpoint accepted")
	}
}

func TestStreamOptions(t *testing.T) {
	argv := []string{"-i", "nUL:", "--output=NUL", `/log:\\.\NUL`, "-I", "NUL", "NUL", "-i", "NUL.txt", "--output=nul suffix", "--", "-i", "NUL"}
	want := []string{"-i", pipe, "--output=" + pipe, "/log:" + pipe, "-I", "NUL", "NUL", "-i", "NUL.txt", "--output=nul suffix", "--", "-i", "NUL"}
	options := []string{"-i", "--output=", "/log:"}
	got, err := toolArgs(argv, options, pipe)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err = toolArgs(argv, options, "fake"); err == nil {
		t.Fatal("invalid endpoint accepted")
	}
}

func TestLiteralNullRedirects(t *testing.T) {
	for _, tc := range []struct {
		raw, want string
		null      streams
	}{
		{`cmd /c echo hi>NUL`, `cmd /c echo hi`, streams{stdout: true}},
		{`cmd /Q /C echo hi 2>>nuL`, `cmd /Q /C echo hi `, streams{stderr: true}},
		{`"X:\shell\cmd.exe" /d /s /C "tool <nul 1> Nul 2>&1"`, `"X:\shell\cmd.exe" /d /s /C "tool "`, streams{true, true, true}},
	} {
		got, s := splitNull(tc.raw)
		if got != tc.want || s != tc.null {
			t.Errorf("%q => %q %+v", tc.raw, got, s)
		}
	}
}

func TestPreserveOtherCommands(t *testing.T) {
	for _, body := range []string{
		`echo "hello >nul"`, `echo a ^>nul`, `echo ok>result`, `echo >NUL.txt`,
		`echo >NULx`, `echo >dir\NUL`, `x >nul && y`, `x | y >nul`, `x <file >nul`,
		`echo %V% >nul`, `echo !V! >nul`, `echo a 2>&1 >nul`, `echo hi 4>nul`,
		`echo hi >nul >nul`, `echo 42>nul`, `echo ok & exit /b 1 >nul`, `>nul`, `echo ok`,
	} {
		raw := "cmd.exe /c " + body
		if got, s := splitNull(raw); got != raw || s != (streams{}) {
			t.Errorf("%q changed to %q %+v", raw, got, s)
		}
	}
}

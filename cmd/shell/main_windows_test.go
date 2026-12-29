package main

import "testing"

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

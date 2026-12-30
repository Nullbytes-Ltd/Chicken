package winbatch

import (
	"slices"
	"strings"
	"testing"
)

func TestScriptPositions(t *testing.T) {
	input := `@call "folder\a.cmd" one && call "%~dp0b.bat" two
echo script.cmd & echo ^& untouched.bat
set "msg=call ignored.cmd && data.cmd"
rem call comment.bat
:: label.cmd
(real.cmd>out) | .\more.BAT`
	want := `@call "folder\ck.cmd" one && call "%~dp0ck.cmd" two
echo script.cmd & echo ^& untouched.bat
set "msg=call ignored.cmd && data.cmd"
rem call comment.bat
:: label.cmd
(ck.cmd>out) | .\ck.cmd`
	var names []string
	got, err := Scripts(input, 8191, func(path string) (string, error) { names = append(names, path); return "ck.cmd", nil })
	if err != nil || got != want || !slices.Equal(names, []string{`folder\a.cmd`, "%~dp0b.bat", "real.cmd", `.\more.BAT`}) {
		t.Fatalf("%q %v %v", got, names, err)
	}
}

func TestScriptLimits(t *testing.T) {
	replace := func(string) (string, error) { return "longer.cmd", nil }
	for _, s := range []string{"\xff\nrun.bat", "run.bat\x00", `echo "hi >nul"`, "test.cmd.bak", `if exist test.cmd echo ok`} {
		if got, err := Scripts(s, 8191, replace); err != nil || got != s {
			t.Errorf("%q => %q, %v", s, got, err)
		}
	}
	if _, err := Scripts("x.cmd", 0, replace); err == nil {
		t.Fatal("ignored size budget")
	}
	if _, err := Scripts("x.cmd "+strings.Repeat("x", 8181), 100, replace); err == nil {
		t.Fatal("accepted oversized expansion")
	}
}

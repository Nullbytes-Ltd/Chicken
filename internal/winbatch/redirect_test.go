package winbatch

import (
	"strings"
	"testing"
)

const pipe = `\\.\pipe\LOCAL\ck-0123456789abcdef0123456789abcdef`

func TestRedirections(t *testing.T) {
	for _, tc := range []struct{ in, out string }{
		{`@type NUL >file && copy "Nul" next >nul`, `@type X:\shell\empty >file && copy "X:\shell\empty" next >#`},
		{`(echo quiet >nul& echo visible) && call tool 2>>"NuL:" < nul`, `(echo quiet >#& echo visible) && call tool 2>>"#" < #`},
		{`>NUL (a | b) 2>NUL && c <NUL>nul 2>&1`, `># (a | b) 2># && c <#># 2>&1`},
		{"@rem >nul\r\n\tcall tool\t>>\tNUL\r\n:: >nul\n", "@rem >nul\r\n\tcall tool\t>>\t#\r\n:: >nul\n"},
		{`set "arg=>NUL" & echo ^>nul & tool >"NUL" 2>nul`, `set "arg=>NUL" & echo ^>nul & tool >"#" 2>#`},
		{`for %%G in (a b) do (call :run %%G >NUL)`, `for %%G in (a b) do (call :run %%G >#)`},
	} {
		want := strings.ReplaceAll(tc.out, "#", pipe)
		got, err := Rewrite(tc.in, pipe, "X:\\", len(want)-len(tc.in))
		if err != nil || got != want {
			t.Errorf("%q => %q, %v; want %q", tc.in, got, err, want)
		}
		if _, err = Rewrite(tc.in, pipe, "X:\\", len(want)-len(tc.in)-1); err == nil {
			t.Errorf("%q ignored size limit", tc.in)
		}
	}
}

func TestPreserveOtherBytes(t *testing.T) {
	for _, s := range []string{
		`echo type nul & echo copy nul`, `echo(type nul`, `echo "a >nul" ^<nul ^>nul`, `set "x=<nul"`, `rem >nul`, `:: >nul`, `:label >nul`,
		`x >NULL >NUL.txt >NUL%ext% >NUL!ext! >NUL^& >nul:file >"NUL"x`,
		`x >>dir\nul >"nul file" >\\.\nul >%out% >!out! 2>&1`, "a >nul\x00", "x\xff >nul",
	} {
		got, err := Rewrite(s, pipe, "X:\\", 0)
		if err != nil || got != s {
			t.Errorf("changed %q => %q, %v", s, got, err)
		}
	}
	if _, err := Rewrite("type NUL", pipe, `X:\ & bad`, 8191); err == nil {
		t.Fatal("untrusted SDK path accepted")
	}
	if _, err := Rewrite(strings.Repeat("x", 8190)+">NUL", pipe, `X:\`, 1<<20); err == nil {
		t.Fatal("accepted oversized command")
	}
	for _, p := range []string{"", pipe + " & echo bad", pipe + "\n", `\\server\share\NUL`, `C:\fake`} {
		if _, err := Rewrite("x >nul", p, "X:\\", 8191); err == nil {
			t.Errorf("accepted %q", p)
		}
	}
}

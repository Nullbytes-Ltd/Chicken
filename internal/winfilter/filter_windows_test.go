package winfilter

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRejectFilterDrift(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "tools", "programs", "vendor.exe")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, value string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	reject := func(alias string) {
		if _, f, err := Open(root, alias); err == nil {
			f.Close()
			t.Fatalf("accepted %q", alias)
		}
	}
	for _, name := range []string{"", "..", "con", "nul", "COM1", "Vendor", "other/vendor", "vendor:stream", strings.Repeat("x", 64)} {
		reject(name)
	}
	// Stand-in bytes exercise the read lock and pin check only, never executed.
	const data = "registered bytes"
	pin := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	write("vendor.exe", data)
	write("stream.txt", "native")
	reject("vendor")
	write("filter.sha256", pin+"\n")
	reject("vendor")
	write("filter.sha256", pin)
	write("stream.txt", "env=VENDOR_STREAM")
	reject("vendor")
	write("stream.txt", "native")
	kind, f, err := Open(root, "vendor")
	if err != nil {
		t.Fatal(err)
	}
	if kind != "nul-filter-v1:vendor:"+pin {
		f.Close()
		t.Fatal("incorrect operation")
	}
	if err := os.WriteFile(f.Name(), []byte("replacement"), 0600); err == nil {
		f.Close()
		t.Fatal("tool writable while selected")
	}
	f.Close()
	write("filter.sha256", "v2:"+pin)
	reject("vendor")
	for _, args := range []string{"{input}\n{input}", "{output}\n{output}", "@options", "--arg=../escape", "/R\n&", "{other}", "/R\r\n{output}", strings.Repeat("-x\n", 32) + "-x"} {
		write("filter.args", args)
		reject("vendor")
	}
	write("filter.args", "-O2\n{input}\n-o\n{output}")
	first, tool, err := Open(root, "vendor")
	if err != nil {
		t.Fatal(err)
	}
	tool.Close()
	if len(tool.Args) != 4 || tool.Args[1] != "{input}" {
		t.Fatal("changed arguments")
	}
	write("filter.args", "-O3\n{input}\n-o\n{output}")
	second, tool, err := Open(root, "vendor")
	if err != nil {
		t.Fatal(err)
	}
	tool.Close()
	if first == second || first == kind {
		t.Fatal("template was not pinned")
	}
	write("vendor.exe", "different bytes")
	reject("vendor")
}

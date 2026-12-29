package pool

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalOwnerApproval(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "chicken")
	if err := Init(dir); err != nil {
		t.Fatal(err)
	}
	expect := func(mode string) *Pool {
		t.Helper()
		p, err := Open(dir)
		if err != nil || p.Policy.Mode != mode {
			t.Fatalf("expected %s, got %+v %v", mode, p, err)
		}
		return p
	}
	v := expect("strict").Policy
	write := func() {
		data, _ := json.Marshal(v)
		if err := os.WriteFile(filepath.Join(dir, "host.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	v.Mode = "trusted"
	v.AllowBusy = true
	write()
	if _, err := Open(dir); err == nil {
		t.Fatal("host policy enabled Trusted")
	}
	v.Mode = "strict"
	write()
	expect("strict")
	approve := func() {
		if err := SetTrusted(dir, true); err != nil {
			t.Fatal(err)
		}
	}
	approve()
	p := expect("trusted")
	if err := p.Policy.Validate(); err != nil {
		t.Fatal(err)
	}
	v.Credits++
	write()
	if p.Policy.Validate() == nil {
		t.Fatal("running policy accepted after edit")
	}
	expect("strict")
	approve()
	path := filepath.Join(dir, approvalName)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	expect("strict")
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".old", path); err != nil {
		t.Fatal(err)
	}
	expect("strict")
	approve()
	p = expect("trusted")
	if err := SetTrusted(dir, false); err != nil {
		t.Fatal(err)
	}
	if p.Policy.Validate() == nil {
		t.Fatal("revoked approval still valid")
	}
	expect("strict")
}

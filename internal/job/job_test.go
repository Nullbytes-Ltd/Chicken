package job

import (
	"strings"
	"testing"
)

func TestStrictWireFormat(t *testing.T) {
	for _, s := range []string{`{"job":{"command":"/bin/sh"}}`, `{"job":{"allow_busy":true}}`, `{}{}`, `{}extra`} {
		if Decode([]byte(s), new(Request)) == nil {
			t.Errorf("accepted %s", s)
		}
	}
	if _, err := Read(strings.NewReader("1234"), 3); err == nil {
		t.Fatal("unbounded read")
	}
}

func TestValidation(t *testing.T) {
	for _, j := range []Job{
		{Kind: C, Input: File{Name: "../main.c"}},
		{Kind: CPP, Input: File{Name: "-include.cpp"}},
		{Kind: C, Input: File{Name: "a.c"}, Files: []File{{Name: "/tmp/evil.h"}}},
		{Kind: C, Input: File{Name: "a.c"}, Files: []File{{Name: "x.h"}, {Name: "x.h"}}},
		{Kind: Lib, Input: File{Name: "file-name.rs"}},
		{Kind: C, Input: File{Name: "a.c", Data: make([]byte, MaxInput+1)}},
		{Kind: Entry, Input: File{Name: "main.rs"}, Files: []File{{Name: "a.h"}}},
		{Kind: Link, Files: []File{{Name: "a.o"}}},
		{Kind: "exec"},
	} {
		if j.Validate(true) == nil {
			t.Errorf("accepted invalid %q / %q", j.Kind, j.Input.Name)
		}
	}
	j := Job{Kind: Link, Files: []File{{Name: "unit0.o"}}}
	if j.Validate(false) == nil || j.Validate(true) != nil {
		t.Error("link must be local only")
	}
}

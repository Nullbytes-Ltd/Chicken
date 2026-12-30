package main

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/winfilter"
)

// A fixed test child for the post-admission file adapter. No registration,
// test key or alternate execution path exists in the shipping worker.
func TestIndexedChild(t *testing.T) {
	if len(os.Args) != 6 || os.Args[1] != "-test.run=TestIndexedChild" {
		t.Skip("test subprocess")
	}
	if strings.Join(os.Args[2:], " ") != "input-2.bin output-1.bin input-1.bin output-2.bin" {
		t.Fatal("wrong child arguments", os.Args)
	}
	a, err := os.ReadFile("input-1.bin")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("input-2.bin")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile("output-1.bin", append([]byte("first-"), b...), 0600); err != nil {
		t.Fatal(err)
	}
	if string(a) != "skip" {
		if err = os.WriteFile("output-2.bin", append([]byte("second-"), a...), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorkerFileSet(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tool := &winfilter.Tool{File: f, Args: []string{"-test.run=TestIndexedChild", "{input:2}", "{output:1}", "{input:1}", "{output:2}"}}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	kind := "nul-filter-v3:fixture:" + strings.Repeat("a", 64) + ":" + strings.Repeat("b", 64) + ":2x2"
	for _, tc := range []struct {
		name, input string
		budget      int
		ok          bool
	}{
		{"success", "A", 128, true}, {"missing", "skip", 128, false}, {"oversize", "A", 17, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.Chdir(t.TempDir()); err != nil {
				t.Fatal(err)
			}
			defer os.Chdir(wd)
			files, size, err := job.JoinFilterFiles([]io.Reader{strings.NewReader(tc.input), strings.NewReader("B")}, []int64{int64(len(tc.input)), 1}, 128)
			if err != nil {
				t.Fatal(err)
			}
			j, err := job.StreamFilter(kind, size, tc.budget, files)
			if err != nil {
				t.Fatal(err)
			}
			var data bytes.Buffer
			err = runFilterSet(j, tool, &data)
			if !tc.ok {
				if err == nil || data.Len() != 0 {
					t.Fatal("returned partial output", err, data.Len())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			parts, err := job.FilterOutputs(kind, data.Bytes())
			if err != nil || len(parts) != 2 || string(parts[0]) != "first-B" || string(parts[1]) != "second-A" {
				t.Fatal("outputs out of order", parts, err)
			}
		})
	}
}

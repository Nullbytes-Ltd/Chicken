package job

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func setID(layout string) string {
	return "nul-filter-v3:tool:" + strings.Repeat("a", 64) + ":" + strings.Repeat("b", 64) + ":" + layout
}

func TestFilterSets(t *testing.T) {
	for _, bad := range []string{"", "1", "1x", "0x2", "01x2", "1x9", "1X2", "8x8:extra", "../../"} {
		if _, _, ok := NULFilter(setID(bad)); ok {
			t.Fatal("malformed file layout", bad)
		}
	}
	for _, n := range []int{1, 2, 8} {
		kind := setID(string(rune('0'+n)) + "x" + string(rune('0'+n)))
		var files []io.Reader
		var sizes []int64
		total := n * 4
		dst := make([]io.Writer, n)
		want := make([][]byte, n)
		for i := range dst {
			want[i] = bytes.Repeat([]byte{0, 255, byte(i)}, i+1)
			files = append(files, bytes.NewReader(want[i]))
			sizes = append(sizes, int64(len(want[i])))
			total += len(want[i])
			dst[i] = new(bytes.Buffer)
		}
		if _, _, err := JoinFilterFiles(files, sizes, total-1); err == nil {
			t.Fatal("aggregate limit ignored")
		}
		r, size, err := JoinFilterFiles(files, sizes, total)
		if err != nil || size != total {
			t.Fatal(size, err)
		}
		data, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		j, err := StreamFilter(kind, size, total, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			frame, length, err := Frame(Request{Job: j})
			if err != nil {
				t.Fatal(err)
			}
			req, err := ReadFrame(frame, length)
			if err != nil {
				t.Fatal(err)
			}
			j, err = req.Job.LimitFilter(total)
			if err != nil {
				t.Fatal(err)
			}
		}
		wire, err := WorkerInput(j)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ReadWorkerInput(wire)
		if err != nil || got.Kind != kind || got.Size() != total || got.OutputLimit() != total {
			t.Fatal("changed frame", err)
		}
		if err := got.CopyFilterInputs(dst); err != nil {
			t.Fatal(err)
		}
		parts, err := FilterOutputs(kind, data)
		if err != nil || len(parts) != n {
			t.Fatal(err)
		}
		for i, w := range want {
			if !bytes.Equal(dst[i].(*bytes.Buffer).Bytes(), w) || !bytes.Equal(parts[i], w) {
				t.Fatal("slot mismatch", i)
			}
		}
	}
}

func TestFilterSetRejectsMalformedTables(t *testing.T) {
	kind := setID("2x2")
	good := []byte{0, 0, 0, 1, 0, 0, 0, 2, 'a', 'b', 'c'}
	for _, bad := range [][]byte{nil, good[:7], good[:10], append(bytes.Clone(good), 0),
		{0, 0, 0, 0, 0, 0, 0, 3, 'a', 'b', 'c'}, {255, 255, 255, 255, 0, 0, 0, 1, 'a', 'b', 'c'}} {
		if _, err := FilterOutputs(kind, bad); err == nil {
			t.Fatal("invalid result accepted")
		}
		if _, err := StreamFilter(kind, len(bad), MaxFilter, bytes.NewReader(bad)); err == nil {
			t.Fatal("invalid input accepted")
		}
	}
	for _, src := range [][]byte{good[:10], append(bytes.Clone(good), 0)} {
		j, err := StreamFilter(kind, len(good), MaxFilter, bytes.NewReader(src))
		if err != nil {
			t.Fatal(err)
		}
		if j.CopyFilterInputs([]io.Writer{io.Discard, io.Discard}) == nil {
			t.Fatal("short or trailing payload survived")
		}
	}
	if _, err := StreamFilter(kind, len(good), 9, bytes.NewReader(good)); err == nil {
		t.Fatal("insufficient output budget")
	}
	if _, err := StreamFilter(setID("3x2"), len(good), MaxFilter, bytes.NewReader(good)); err == nil {
		t.Fatal("missing input")
	}
}

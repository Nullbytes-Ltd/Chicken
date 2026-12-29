package job

import (
	"bytes"
	"encoding/binary"
	"io"
	"strings"
	"testing"
)

func TestStreamRoundTrip(t *testing.T) {
	// Include all byte values to check that no hop transcodes the source.
	data := make([]byte, MaxInput+4147)
	for i := range data {
		data[i] = byte(i * 31)
	}
	for _, kind := range []string{PreC, PreCPP} {
		src := bytes.NewReader(data)
		j, err := StreamUnit(kind, []string{"-O2", "-fPIC"}, len(data), src)
		if err != nil {
			t.Fatal(err)
		}
		for _, req := range []Request{{Job: j}, {Job: j, Image: "test", Offer: "digest"}} {
			req.Job = j
			wire, n, err := Frame(req)
			if err != nil || n > int64(len(data)+maxHeader+4) {
				t.Fatal(n, err)
			}
			decoded, err := ReadFrame(wire, n)
			if err != nil || decoded.Offer != req.Offer || decoded.Image != req.Image {
				t.Fatal(err)
			}
			j = decoded.Job
			if src.Len() != len(data) {
				t.Fatal("relay read source before admission")
			}
		}
		input, err := WorkerInput(j)
		if err != nil {
			t.Fatal(err)
		}
		worker, err := ReadWorkerInput(input)
		if err != nil || worker.Kind != kind || worker.Size() != len(data) || len(worker.Input.Data) != 0 || len(worker.Flags) != 2 || worker.Validate(true) != nil {
			t.Fatal(worker, err)
		}
		var got bytes.Buffer
		if err = worker.CopySource(&got); err != nil || !bytes.Equal(got.Bytes(), data) {
			t.Fatal(err, "changed source")
		}
	}
}

func TestStreamSizeAndTruncation(t *testing.T) {
	for _, size := range []int{-1, 0, MaxInput, MaxInput + 1, MaxPreprocessed, MaxPreprocessed + 1} {
		_, err := StreamUnit(PreC, nil, size, strings.NewReader(""))
		if (err == nil) != (size > MaxInput && size <= MaxPreprocessed) {
			t.Fatal(size, err)
		}
	}
	j, err := StreamUnit(PreCPP, nil, MaxInput+1, strings.NewReader("short"))
	if err != nil {
		t.Fatal(err)
	}
	wire, n, err := Frame(Request{Job: j})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(wire)
	for _, length := range []int64{0, n - 1, n + 1, 1 << 40} {
		if _, err := ReadFrame(bytes.NewReader(raw), length); err == nil {
			t.Fatalf("accepted length %d", length)
		}
	}
	if _, err := ReadWorkerInput(bytes.NewReader(raw[:7])); err == nil {
		t.Fatal("accepted truncated header")
	}
	for _, bad := range [][]byte{raw, append(raw, make([]byte, MaxInput)...)} {
		w, err := ReadWorkerInput(bytes.NewReader(bad))
		if err != nil {
			t.Fatal(err)
		}
		if w.CopySource(io.Discard) == nil {
			t.Fatal("short or trailing input survived")
		}
	}
}

// Exercise the full limit without holding the translation unit in RAM.
type repeatedByte struct{}

func (repeatedByte) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestMaximumStream(t *testing.T) {
	j, err := StreamUnit(PreC, nil, MaxPreprocessed, io.LimitReader(repeatedByte{}, MaxPreprocessed))
	if err != nil {
		t.Fatal(err)
	}
	wire, n, err := Frame(Request{Job: j})
	if err != nil {
		t.Fatal(err)
	}
	r, err := ReadFrame(wire, n)
	if err != nil {
		t.Fatal(err)
	}
	in, err := WorkerInput(r.Job)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReadWorkerInput(in)
	if err != nil || got.Size() != MaxPreprocessed {
		t.Fatal(got.Size(), err)
	}
	if err := got.CopySource(io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestStreamBoundary(t *testing.T) {
	for _, h := range []string{
		`{"kind":"cargo","size":2097153}`, `{"kind":"link","size":2097153}`, `{"kind":"cargo-rlib","size":2097153}`,
		`{"kind":"c","size":2097153}`, `{"kind":"clang-i","size":2097153,"file":"../bad.c"}`,
		`{"kind":"clang-i","size":2097153,"flags":["-fplugin=foo"]}`, `{"kind":"clang-ii","size":2097153,"flags":["@args"]}`,
		`{"kind":"clang-i","size":2097153,"files":[]}`, `{"kind":"clang-i","size":2097153,"flags":["-o"]}`,
		`{"kind":"clang-i","size":2097153}{}`, `{"kind":"clang-i","size":33554433}`, strings.Repeat("x", maxHeader+1),
	} {
		raw := binary.BigEndian.AppendUint32(nil, uint32(len(h)))
		if _, err := ReadFrame(bytes.NewReader(append(raw, h...)), -1); err == nil {
			t.Fatal("accepted invalid header")
		}
	}
	j := Job{Kind: PreC, Input: File{Name: "unit.i", Data: make([]byte, MaxInput+1)}}
	if j.Validate(false) == nil {
		t.Fatal("legacy JSON input cap widened")
	}
	if _, err := StreamUnit(PreC, nil, MaxInput+1, nil); err == nil {
		t.Fatal("nil source accepted")
	}
}

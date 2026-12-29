package job

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// The legacy JSON envelope and all its limits stay unchanged. Only a
// preprocessed Clang unit can use this fixed-length, uncompressed format.
// Each hop validates the small header before forwarding any source bytes.
const (
	MaxPreprocessed = 32 << 20
	maxHeader       = 24 << 10
	StreamType      = "application/vnd.chicken.preprocessed-v1"
)

type unitStream struct {
	r    io.Reader
	size int
}

// CompileRequest builds a single-use request for either the private relay
// (job only) or the authenticated worker (job plus negotiated offer).
func CompileRequest(ctx context.Context, url string, req Request) (*http.Request, error) {
	var body io.Reader
	var size int64
	contentType := "application/json"
	if req.Job.Streamed() {
		var err error
		body, size, err = Frame(req)
		if err != nil {
			return nil, err
		}
		contentType = StreamType
	} else {
		var v any = req
		if req.Offer == "" && req.Image == "" {
			v = req.Job
		}
		raw, err := json.Marshal(v)
		if err != nil || len(raw) > MaxWire {
			return nil, errors.New("request too large")
		}
		body, size = bytes.NewReader(raw), int64(len(raw))
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, url, body)
	if err != nil {
		return nil, err
	}
	r.ContentLength = size
	r.Header.Set("Content-Type", contentType)
	return r, nil
}

type streamHeader struct {
	Kind  string   `json:"kind"`
	Flags []string `json:"flags,omitempty"`
	Size  int      `json:"size"`
	Offer string   `json:"offer,omitempty"`
	Image string   `json:"image,omitempty"`
}

func (j Job) Streamed() bool { return j.stream != nil }

func StreamUnit(kind string, flags []string, size int, src io.Reader) (Job, error) {
	name := "unit.i"
	if kind == PreCPP {
		name = "unit.ii"
	}
	j := Job{Kind: kind, Input: File{Name: name}, Flags: flags, stream: &unitStream{r: src, size: size}}
	if err := j.Validate(false); err != nil {
		return Job{}, err
	}
	return j, nil
}

// Frame is a four-byte network-order header length, strict JSON metadata,
// then exactly Size bytes. There is no filename, compression or command.
func Frame(req Request) (io.Reader, int64, error) {
	j := req.Job
	if !j.Streamed() || j.Validate(false) != nil {
		return nil, 0, errors.New("invalid streamed unit")
	}
	h, err := json.Marshal(streamHeader{Kind: j.Kind, Flags: j.Flags, Size: j.Size(), Image: req.Image, Offer: req.Offer})
	if err != nil || len(h) > maxHeader {
		return nil, 0, errors.New("invalid stream metadata")
	}
	var prefix [4]byte
	binary.BigEndian.PutUint32(prefix[:], uint32(len(h)))
	size := int64(j.Size())
	return io.MultiReader(bytes.NewReader(prefix[:]), bytes.NewReader(h), io.LimitReader(j.stream.r, size)), 4 + int64(len(h)) + size, nil
}

// HTTP requires a known length. Only the worker's stdin uses -1 and
// verifies EOF immediately after the source before starting Clang.
func ReadFrame(r io.Reader, total int64) (Request, error) {
	invalid := errors.New("invalid preprocessed frame")
	if total != -1 && (total <= MaxInput || total > MaxPreprocessed+maxHeader+4) {
		return Request{}, invalid
	}
	var prefix [4]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return Request{}, err
	}
	n := binary.BigEndian.Uint32(prefix[:])
	if n == 0 || n > maxHeader {
		return Request{}, invalid
	}
	header := make([]byte, n)
	var h streamHeader
	if _, err := io.ReadFull(r, header); err != nil || bytes.Count(header, []byte(",")) > 70 || Decode(header, &h) != nil ||
		h.Size <= MaxInput || h.Size > MaxPreprocessed || total != -1 && total != int64(4+len(header)+h.Size) {
		return Request{}, invalid
	}
	j, err := StreamUnit(h.Kind, h.Flags, h.Size, r)
	if err != nil {
		return Request{}, err
	}
	return Request{Job: j, Image: h.Image, Offer: h.Offer}, nil
}

// WorkerInput forwards raw bytes via the existing sandbox stdin pipe.
// Large sources are never marshaled through JSON or staged by the agent.
func WorkerInput(j Job) (io.Reader, error) {
	if j.Streamed() {
		r, _, err := Frame(Request{Job: j})
		return r, err
	}
	data, err := json.Marshal(j)
	return bytes.NewReader(data), err
}

func ReadWorkerInput(src io.Reader) (Job, error) {
	r := bufio.NewReader(src)
	first, err := r.Peek(1)
	if err != nil {
		return Job{}, err
	}
	if first[0] == 0 { // maxHeader is less than 2^24, so all frames start with zero.
		req, err := ReadFrame(r, -1)
		if err != nil || req.Offer != "" || req.Image != "" {
			return Job{}, errors.New("invalid worker frame")
		}
		return req.Job, nil
	}
	data, err := Read(r, 46<<20)
	if err != nil {
		return Job{}, err
	}
	var j Job
	err = Decode(data, &j)
	return j, err
}

// CopySource runs inside the existing compile sandbox. A short transfer
// or unexpected trailing bytes fail the unit before compiler execution.
func (j Job) CopySource(dst io.Writer) error {
	if !j.Streamed() {
		return errors.New("missing streamed input")
	}
	if _, err := io.CopyN(dst, j.stream.r, int64(j.stream.size)); err != nil {
		return err
	}
	var extra [1]byte
	if n, err := io.ReadFull(j.stream.r, extra[:]); n != 0 || err != io.EOF {
		return errors.New("unexpected data after preprocessed input")
	}
	return nil
}

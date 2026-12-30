package job

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
)

// A v3 payload is one big-endian uint32 length per registered slot followed
// by the raw files in slot order. No path, mode, compression or archive.
const MaxFilterFiles = 8

var errFileTable = errors.New("invalid or oversized signed filter file set")

// JoinFilterFiles streams checked, locked files without concatenating them
// in memory. The table counts toward the same per-direction slot budget.
func JoinFilterFiles(files []io.Reader, sizes []int64, limit int) (io.Reader, int, error) {
	if len(files) < 1 || len(files) > MaxFilterFiles || len(files) != len(sizes) || limit < 1 || limit > MaxFilter {
		return nil, 0, errFileTable
	}
	header := make([]byte, 4*len(files))
	total := len(header)
	readers := []io.Reader{bytes.NewReader(header)}
	for i, size := range sizes {
		if files[i] == nil || size < 1 || size > int64(limit-total) {
			return nil, 0, errFileTable
		}
		binary.BigEndian.PutUint32(header[i*4:], uint32(size))
		readers = append(readers, io.LimitReader(files[i], size))
		total += int(size)
	}
	return io.MultiReader(readers...), total, nil
}

func readFileTable(r io.Reader, count, total int) ([]byte, []int, error) {
	if count < 1 || count > MaxFilterFiles || total < 5*count || total > MaxFilter {
		return nil, nil, errFileTable
	}
	header := make([]byte, 4*count)
	if _, err := io.ReadFull(r, header); err != nil {
		return nil, nil, errFileTable
	}
	left := total - len(header)
	sizes := make([]int, count)
	for i := range sizes {
		n := binary.BigEndian.Uint32(header[4*i:])
		if n == 0 || n > uint32(left) {
			return nil, nil, errFileTable
		}
		sizes[i] = int(n)
		left -= int(n)
	}
	if left != 0 {
		return nil, nil, errFileTable
	}
	return header, sizes, nil
}

// CopyFilterInputs runs inside the LPAC before launching the approved tool.
func (j Job) CopyFilterInputs(dst []io.Writer) error {
	count, _ := FilterCounts(j.Kind)
	if count == 0 || len(dst) != count || j.Validate(false) != nil {
		return errFileTable
	}
	_, sizes, err := readFileTable(j.stream.r, count, j.Size())
	if err != nil {
		return err
	}
	for i, n := range sizes {
		if _, err := io.CopyN(dst[i], j.stream.r, int64(n)); err != nil {
			return err
		}
	}
	return streamEOF(j.stream.r)
}

// FilterOutputs returns slices of one bounded, complete response. Check
// every boundary before the caller opens any destination for writing.
func FilterOutputs(kind string, data []byte) ([][]byte, error) {
	_, count := FilterCounts(kind)
	header, sizes, err := readFileTable(bytes.NewReader(data), count, len(data))
	if err != nil {
		return nil, err
	}
	data = data[len(header):]
	outputs := make([][]byte, count)
	for i, n := range sizes {
		outputs[i] = data[:n:n]
		data = data[n:]
	}
	return outputs, nil
}

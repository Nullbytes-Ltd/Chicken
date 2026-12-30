package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/winfilter"
)

// Only the approved local argument template determines the invocation.
// The request supplies data for indexed slots, never strings or filenames.
func runFilterSet(j job.Job, tool *winfilter.Tool, dst io.Writer) error {
	in, out, err := winfilter.Slots(tool.Args)
	n, m := job.FilterCounts(j.Kind)
	if err != nil || len(in) != n || len(out) != m {
		return errors.New("filter file layout mismatch")
	}
	args := append([]string(nil), tool.Args...)
	inputs := make([]string, n)
	outputs := make([]string, m)
	for i, pos := range in {
		inputs[i] = fmt.Sprintf("input-%d.bin", i+1)
		args[pos] = inputs[i]
	}
	for i, pos := range out {
		outputs[i] = fmt.Sprintf("output-%d.bin", i+1)
		args[pos] = outputs[i]
	}
	if err := stageFilterInputs(j, inputs); err != nil {
		return err
	}
	// Keep inputs read-only while the child runs. Open all results after it
	// exits and validate the complete set before returning a single byte.
	for _, path := range inputs {
		f, err := winfilter.ReadRegular(path)
		if err != nil {
			return err
		}
		defer f.Close()
	}
	cmd := exec.Command(tool.Name(), args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	result, err := winfilter.OpenFiles(outputs, j.OutputLimit())
	if err != nil {
		return fmt.Errorf("signed filter results: %w", err)
	}
	defer result.Close()
	_, err = io.CopyN(dst, result, int64(result.Size))
	return err
}

func stageFilterInputs(j job.Job, paths []string) (err error) {
	files := make([]io.Writer, 0, len(paths))
	for _, path := range paths {
		f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		defer func() { err = errors.Join(err, f.Close()) }()
		files = append(files, f)
	}
	return j.CopyFilterInputs(files)
}

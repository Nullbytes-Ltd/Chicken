// Package build turns an explicit input list into compile tasks, then sends
// the ordered results to a single local linker.
package build

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/remote"
)

type Worker struct {
	Name string
	Run  remote.Runner
}

type plan struct {
	tasks []job.Job
	link  job.Job
}

func readInputs(paths []string, output string) ([]job.File, error) {
	if len(paths) == 0 || len(paths) > job.MaxFiles {
		return nil, fmt.Errorf("supply 1 to %d files", job.MaxFiles)
	}
	var inputs []job.File
	remaining := 8 << 20
	target, _ := os.Stat(output)
	for _, path := range paths {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || (target != nil && os.SameFile(info, target)) {
			return nil, fmt.Errorf("unsafe input or output collision: %q", path)
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		b, err := job.Read(f, min(remaining, job.MaxInput))
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("%q: %w", path, err)
		}
		remaining -= len(b)
		inputs = append(inputs, job.File{Name: filepath.Base(path), Data: b})
	}
	return inputs, nil
}

func makePlan(inputs []job.File) (plan, error) {
	var p plan
	var headers, rust []job.File
	names := map[string]bool{}
	for _, f := range inputs {
		if names[f.Name] {
			return p, errors.New("input basenames must be unique")
		}
		names[f.Name] = true
		switch filepath.Ext(f.Name) {
		case ".rs":
			rust = append(rust, f)
		case ".c":
			p.tasks = append(p.tasks, job.Job{Kind: job.C, Input: f})
		case ".cc", ".cpp", ".cxx":
			p.tasks = append(p.tasks, job.Job{Kind: job.CPP, Input: f})
		default:
			if !job.Header(f.Name) {
				return p, fmt.Errorf("unsupported input %q", f.Name)
			}
			headers = append(headers, f)
		}
	}
	if len(rust) > 0 {
		if len(rust) != len(inputs) {
			return p, errors.New("build Rust separately from C/C++")
		}
		if len(rust) == 1 {
			p.tasks = []job.Job{{Kind: job.Entry, Input: rust[0]}}
			p.link.Kind = job.RustStart
		} else {
			p.link = job.Job{Kind: job.RustLink, Input: rust[0]}
			for _, f := range rust[1:] {
				p.tasks = append(p.tasks, job.Job{Kind: job.Lib, Input: f})
			}
		}
	} else {
		p.link.Kind = job.Link
		for i := range p.tasks {
			p.tasks[i].Files = headers
		}
	}
	if len(p.tasks) == 0 {
		return p, errors.New("missing compilation unit")
	}
	for i, j := range p.tasks {
		if err := j.Validate(false); err != nil {
			return p, fmt.Errorf("%q: %w", j.Input.Name, err)
		}
		name := fmt.Sprintf("unit%d.o", i)
		if j.Kind == job.Entry {
			name = "libchicken_entry.rlib"
		}
		if j.Kind == job.Lib {
			name = "lib" + job.Crate(j.Input.Name) + ".rlib"
		}
		p.link.Files = append(p.link.Files, job.File{Name: name})
	}
	return p, p.link.Validate(true)
}

func (p plan) execute(ctx context.Context, workers []Worker, local Worker, log io.Writer) ([]byte, error) {
	if len(workers) == 0 || len(workers) > 16 {
		return nil, errors.New("supply 1 to 16 worker lanes")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var first error
	total := p.link.Size()
	var credits int64
	// One goroutine per lane. The assignment is stable even if replies reorder.
	for lane, w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := lane; i < len(p.tasks) && ctx.Err() == nil; i += len(workers) {
				j := p.tasks[i]
				result := w.Run(ctx, j)
				mu.Lock()
				credits += result.Credits
				fmt.Fprintf(log, "%s  %s  %d credits\n", w.Name, j.Input.Name, result.Credits)
				total += len(result.Data)
				if first == nil {
					switch {
					case result.Error != "":
						first = fmt.Errorf("%s on %s: %s", j.Input.Name, w.Name, clean(result.Error))
					case len(result.Data) == 0 || len(result.Data) > job.MaxObject || total > job.MaxLink:
						first = errors.New("invalid or excessive linker input")
					default:
						p.link.Files[i].Data = result.Data
					}
					if first != nil {
						cancel()
					}
				}
				mu.Unlock()
				if ctx.Err() != nil {
					return
				}
			}
		}()
	}
	wg.Wait()
	if first != nil {
		return nil, first
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := p.link.Validate(true); err != nil {
		return nil, err
	}
	result := local.Run(ctx, p.link)
	fmt.Fprintf(log, "local  link  %d credits\nbuild total  %d credits\n", result.Credits, credits+result.Credits)
	if result.Error != "" {
		return nil, fmt.Errorf("link: %s", clean(result.Error))
	}
	if len(result.Data) == 0 || len(result.Data) > job.MaxLink {
		return nil, errors.New("invalid link output")
	}
	return result.Data, nil
}

// Compiler diagnostics can contain source text and terminal control codes.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if (r < 32 && r != '\n' && r != '\t') || (r >= 127 && r < 160) {
			return -1
		}
		return r
	}, s)
}

func Build(ctx context.Context, paths []string, output string, workers []Worker, local Worker, log io.Writer) error {
	inputs, err := readInputs(paths, output)
	if err != nil {
		return err
	}
	p, err := makePlan(inputs)
	if err != nil {
		return err
	}
	data, err := p.execute(ctx, workers, local, log)
	if err != nil {
		return err
	}
	return Save(ctx, output, data)
}

// Save replaces the destination only after a complete artifact is available.
func Save(ctx context.Context, output string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(output), ".chicken-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil && !bytes.HasPrefix(data, []byte("!<arch>\n")) {
		err = f.Chmod(0700)
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return os.Rename(f.Name(), output)
}

package relay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

// Prepared owns the temporary file, if any, until dispatch finishes.
type Prepared struct {
	job.Job
	file *os.File
}

func (p *Prepared) Close() {
	if p.file != nil {
		p.file.Close()
		os.Remove(p.file.Name())
		p.file = nil
	}
}

// Each project has a private temporary directory. Exclusive creates limit
// all of its concurrent wrappers together to two large staging files.
// The files are never shared with an agent or opened by a host process.
func stage() (*os.File, error) {
	for _, name := range []string{"chicken-unit-0.tmp", "chicken-unit-1.tmp"} {
		f, err := os.OpenFile(filepath.Join(os.TempDir(), name), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if !errors.Is(err, os.ErrExist) {
			return f, err
		}
	}
	return nil, nil
}

// Preprocess keeps small units in memory. Larger units must finish
// successfully in the initiating sandbox before any upload can start.
func Preprocess(ctx context.Context, cmd *exec.Cmd, cpp bool, flags []string) (Prepared, bool, error) {
	if len(flags) > 64 {
		return Prepared{}, false, nil
	}
	for _, flag := range flags {
		if !job.ClangOption(flag) {
			return Prepared{}, false, nil
		}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Prepared{}, false, err
	}
	if err = cmd.Start(); err != nil {
		return Prepared{}, false, err
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, job.MaxInput+1))
	kind, name := job.PreC, "unit.i"
	if cpp {
		kind, name = job.PreCPP, "unit.ii"
	}
	if readErr == nil && len(data) > job.MaxInput {
		return stageUnit(ctx, cmd, stdout, kind, flags, data)
	}
	if readErr != nil {
		stdout.Close()
	}
	err = cmd.Wait()
	if readErr != nil {
		return Prepared{}, false, readErr
	}
	if err != nil || len(data) == 0 {
		return Prepared{}, false, err
	}
	j := job.Job{Kind: kind, Input: job.File{Name: name, Data: data}, Flags: flags}
	return Prepared{Job: j}, true, nil
}

func stageUnit(ctx context.Context, cmd *exec.Cmd, stdout io.ReadCloser, kind string, flags []string, prefix []byte) (Prepared, bool, error) {
	f, err := stage()
	if f == nil {
		stdout.Close()
		cmd.Wait()
		// Both slots occupied: compile as usual in the project sandbox.
		return Prepared{}, false, err
	}
	p := Prepared{file: f}
	keep := false
	defer func() {
		if !keep {
			p.Close()
		}
	}()
	n, err := f.Write(prefix)
	size := int64(n)
	if err == nil {
		m, e := io.Copy(f, io.LimitReader(stdout, job.MaxPreprocessed-size))
		size += m
		err = e
	}
	oversized := false
	if err == nil && size == job.MaxPreprocessed {
		var extra [1]byte
		n, e := io.ReadFull(stdout, extra[:])
		oversized = n > 0
		if e != io.EOF {
			err = e
		}
	}
	if err != nil || oversized {
		stdout.Close()
	}
	exit := cmd.Wait()
	if ctx.Err() != nil {
		return Prepared{}, false, ctx.Err()
	}
	if err != nil {
		return Prepared{}, false, err
	}
	if oversized {
		reportOversize(ctx)
		return Prepared{}, false, nil
	}
	if exit != nil {
		return Prepared{}, false, exit
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return Prepared{}, false, err
	}
	p.Job, err = job.StreamUnit(kind, flags, int(size), f)
	keep = err == nil
	return p, keep, err
}

var client = &http.Client{
	Timeout:       340 * time.Second,
	Transport:     &http.Transport{DialContext: Dial, DisableKeepAlives: true, DisableCompression: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func reportOversize(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://chicken/oversize", nil)
	if err == nil {
		if res, err := client.Do(req); err == nil {
			res.Body.Close()
		}
	}
}

// Compile uses only the project's private IPC endpoints. A nil artifact with
// no error selects a local compiler lane. Filters require a remote result. Never
// silently retry an agent or transport failure in the initiating sandbox.
func Compile(ctx context.Context, j job.Job) ([]byte, error) {
	return compile(ctx, client, j)
}

func compile(ctx context.Context, c *http.Client, j job.Job) ([]byte, error) {
	_, _, filter := job.NULFilter(j.Kind)
	if !j.IsUnit() && !filter {
		return nil, errors.New("expected a compiler unit")
	}
	if err := j.Validate(false); err != nil {
		return nil, err
	}
	endpoint := "http://chicken/compile"
	if filter {
		endpoint = "http://chicken/filter"
	}
	req, err := job.CompileRequest(ctx, endpoint, job.Request{Job: j})
	if err != nil {
		return nil, err
	}
	res, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if !filter && res.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("relay rejected %s (%d)", j.Input.Name, res.StatusCode)
	}
	if job.BinaryFilter(j.Kind) {
		result := job.ReadFilterResult(res, j.OutputLimit())
		if result.Error != "" {
			return nil, errors.New(result.Error)
		}
		return result.Data, nil
	}
	raw, err := job.Read(res.Body, 12<<20)
	var result job.Result
	if err != nil || job.Decode(raw, &result) != nil {
		return nil, errors.New("invalid compiler reply")
	}
	if result.Error != "" {
		return nil, errors.New(result.Error)
	}
	if len(result.Data) == 0 || len(result.Data) > job.MaxObject {
		return nil, errors.New("invalid compiler artifact")
	}
	return result.Data, nil
}

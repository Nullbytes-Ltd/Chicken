package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

// Preprocess runs the initiating compiler with its local headers, defines
// and generated inputs. Only the expanded unit and validated flags travel.
// Empty and oversized units need the original local compiler invocation.
func Preprocess(cmd *exec.Cmd, cpp bool, flags []string) (job.Job, bool, error) {
	if len(flags) > 64 {
		return job.Job{}, false, nil
	}
	for _, flag := range flags {
		if !job.ClangOption(flag) {
			return job.Job{}, false, nil
		}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return job.Job{}, false, err
	}
	if err = cmd.Start(); err != nil {
		return job.Job{}, false, err
	}
	data, readErr := job.Read(stdout, job.MaxInput)
	if readErr != nil {
		stdout.Close()
	}
	err = cmd.Wait()
	if readErr != nil {
		return job.Job{}, false, nil
	}
	if err != nil {
		return job.Job{}, false, err
	}
	if len(data) == 0 {
		return job.Job{}, false, nil
	}
	j := job.Job{Kind: job.PreC, Input: job.File{Name: "unit.i", Data: data}, Flags: flags}
	if cpp {
		j.Kind = job.PreCPP
		j.Input.Name = "unit.ii"
	}
	return j, true, nil
}

// Compile uses only the project's private IPC endpoint. A nil artifact with
// no error means the scheduler explicitly selected a local lane. Never
// silently retry an agent or transport failure in the initiating sandbox.
func Compile(ctx context.Context, j job.Job) ([]byte, error) {
	if !j.IsUnit() {
		return nil, errors.New("expected a compiler unit")
	}
	if err := j.Validate(false); err != nil {
		return nil, err
	}
	b, err := json.Marshal(j)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://chicken/compile", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return compile(client, req, j.Input.Name)
}

var client = &http.Client{
	Timeout:       340 * time.Second,
	Transport:     &http.Transport{DialContext: Dial, DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func compile(c *http.Client, req *http.Request, name string) ([]byte, error) {
	res, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("relay rejected %s (%d)", name, res.StatusCode)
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

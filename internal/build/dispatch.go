package build

import (
	"context"
	"fmt"
	"io"
	"sync"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/remote"
)

// Project lanes only see typed compiler requests. All TLS material stays
// outside the project container, including during build script execution.
func Dispatch(workers []Worker, log io.Writer) (remote.Runner, func()) {
	lanes := make(chan Worker, len(workers))
	enabled := false
	for _, w := range workers {
		if w.Name != "local" {
			enabled = true
		}
		lanes <- w
	}
	if !enabled {
		return nil, func() {}
	}
	var mu sync.Mutex
	var jobs int
	var credits int64
	run := func(ctx context.Context, j job.Job) job.Result {
		var w Worker
		select {
		case <-ctx.Done():
			return job.Result{Error: ctx.Err().Error()}
		case w = <-lanes:
		}
		defer func() { lanes <- w }()
		if w.Name == "local" {
			return job.Result{}
		}
		result := w.Run(ctx, j)
		mu.Lock()
		if j.Streamed() && result.Error == "" && len(result.Data) == 0 {
			fmt.Fprintf(log, "local  %s  %d bytes exceed the selected worker's advertised input limit\n", j.Kind, j.Size())
			mu.Unlock()
			return result
		}
		jobs++
		credits += result.Credits
		detail := ""
		if j.Streamed() {
			detail = fmt.Sprintf("  streamed %d bytes", j.Size())
		}
		fmt.Fprintf(log, "%s  %s  %s  %d credits%s\n", w.Name, j.Kind, clean(j.Input.Name), result.Credits, detail)
		mu.Unlock()
		return result
	}
	report := func() {
		mu.Lock()
		defer mu.Unlock()
		if jobs == 0 {
			fmt.Fprintln(log, "no remote units dispatched, project used the initiating sandbox")
			return
		}
		fmt.Fprintf(log, "remote  %d operations  %d credits\n", jobs, credits)
	}
	return run, report
}

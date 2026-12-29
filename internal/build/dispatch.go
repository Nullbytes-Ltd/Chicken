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
		jobs++
		credits += result.Credits
		fmt.Fprintf(log, "%s  %s  %s  %d credits\n", w.Name, j.Kind, clean(j.Input.Name), result.Credits)
		mu.Unlock()
		return result
	}
	report := func() {
		mu.Lock()
		defer mu.Unlock()
		if jobs == 0 {
			fmt.Fprintln(log, "no eligible units dispatched remotely, project used the initiating sandbox")
			return
		}
		fmt.Fprintf(log, "remote  %d operations  %d credits\n", jobs, credits)
	}
	return run, report
}

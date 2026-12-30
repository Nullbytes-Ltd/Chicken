//go:build !windows

package main

import (
	"errors"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

func runFilter(job.Job) error {
	return errors.New("signed NUL filters require Windows LPAC")
}

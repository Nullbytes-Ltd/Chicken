//go:build !darwin && !linux && !windows

package pool

import (
	"context"
	"errors"
)

var unsupported = errors.New("Chicken pools require Linux with rootless Podman and cgroup v2")

func (*Pool) acquire() (int, func(), error) { return 0, nil, unsupported }
func (*Pool) adjust(int64) (int64, error)   { return 0, unsupported }
func newProbe(Policy) func(context.Context) error {
	return func(context.Context) error { return unsupported }
}

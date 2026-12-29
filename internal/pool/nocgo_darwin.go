//go:build darwin && !cgo

package pool

import "errors"

func readSample() (sample, error) { return sample{}, errors.New("macOS host monitoring requires cgo") }

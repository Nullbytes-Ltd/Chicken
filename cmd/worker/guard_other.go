//go:build !darwin && !linux && !windows

package main

import "errors"

func checkSandbox() error { return errors.New("the worker requires Linux cgroup v2") }

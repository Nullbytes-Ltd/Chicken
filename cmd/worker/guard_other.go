//go:build !linux

package main

import "errors"

func checkSandbox() error { return errors.New("the worker requires Linux cgroup v2") }

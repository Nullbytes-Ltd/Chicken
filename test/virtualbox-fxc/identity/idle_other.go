//go:build !windows

package main

import "errors"

func readCounters() (counters, error) { return counters{}, errors.New("requires a Windows guest") }

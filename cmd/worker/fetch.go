package main

import (
	"io"
	"os"
)

func fetchCargo() ([]string, error) {
	var flags []string
	if _, err := os.Stat("Cargo.lock"); err == nil {
		flags = append(flags, "--locked")
	}
	probe := tool("cargo", append([]string{"fetch", "--offline"}, flags...)...)
	probe.Stderr = io.Discard

	if probe.Run() == nil {
		return flags, nil
	} // Path dependencies or vendored sources.

	return localRegistry(flags)
}

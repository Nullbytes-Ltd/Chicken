package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Nullbytes-Ltd/Chicken/internal/winbatch"
)

// Match only option values explicitly designated as streams by the owner.
// Preserve case-sensitive flags, unrelated arguments and everything after --.
func toolArgs(args, options []string, pipe string) ([]string, error) {
	if !winbatch.ValidPipe(pipe) {
		return nil, errors.New("missing private project stream")
	}
	null := func(value string) bool {
		switch strings.ToLower(value) {
		case "nul", "nul:", `\\.\nul`, `\\?\nul`:
			return true
		}
		return false
	}
	out := append([]string(nil), args...)
	for i := 0; i < len(out); i++ {
		if out[i] == "--" {
			break
		}
		for _, option := range options {
			if strings.HasSuffix(option, "=") || strings.HasSuffix(option, ":") {
				if value, ok := strings.CutPrefix(out[i], option); ok && null(value) {
					out[i] = option + pipe
					break
				}
			} else if out[i] == option && i+1 < len(out) {
				i++
				if null(out[i]) {
					out[i] = pipe
				}
				break
			}
		}
	}
	return out, nil
}

// The launcher and the corresponding unmodified program are paired in
// the read-only SDK. No PATH lookup or second shell parses the arguments.
func runTool(self string) error {
	name := filepath.Base(self)
	dir := filepath.Join(filepath.Dir(self), "programs", name)
	data, err := os.ReadFile(filepath.Join(dir, "paths.txt"))
	if err != nil {
		return err
	}
	args, err := toolArgs(os.Args[1:], strings.Fields(string(data)), os.Getenv("CHICKEN_NUL"))
	if err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(dir, name), args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

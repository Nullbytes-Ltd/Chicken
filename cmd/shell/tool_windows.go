package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/relay"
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

var streamVariable = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]{0,62}$")

func toolEnvironment(dir, pipe string) ([]string, error) {
	mode, err := os.ReadFile(filepath.Join(dir, "stream.txt"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if string(mode) == "native" {
		if os.Getenv("CHICKEN_WINDOWS_NUL") != "native" || !winbatch.NativeNUL() {
			return nil, fmt.Errorf("%s requires native Windows NUL inside Strict LPAC. Check chicken capabilities on the initiator", filepath.Base(dir))
		}
		return nil, nil
	}
	key, ok := strings.CutPrefix(string(mode), "env=")
	if !ok || !streamVariable.MatchString(key) || !winbatch.ValidPipe(pipe) {
		return nil, errors.New("invalid project stream setting")
	}
	// Preserve explicit configuration.
	if _, present := os.LookupEnv(key); present {
		return nil, nil
	}
	return append(os.Environ(), key+"="+pipe), nil
}

// The launcher and the corresponding program are paired in
// the read-only SDK. No PATH lookup or second shell parses the arguments.
func runTool(self string) error {
	name := filepath.Base(self)
	for _, kind := range strings.Split(os.Getenv("CHICKEN_NUL_FILTERS"), ",") {
		if alias, _, ok := job.NULFilter(kind); ok && strings.EqualFold(name, alias+".exe") {
			if job.BinaryFilter(kind) {
				dir := filepath.Join(filepath.Dir(self), "programs", name)
				return runFileFilter(dir, alias, kind, os.Args[1:])
			}
			if len(os.Args) != 1 {
				return errors.New("signed NUL filters accept only stdin, without arguments")
			}
			data, err := job.Read(os.Stdin, job.MaxInput)
			if err != nil {
				return fmt.Errorf("read NUL filter input: %w", err)
			}
			out, err := relay.Compile(context.Background(), job.Job{Kind: kind, Input: job.File{Name: "stdin", Data: data}})
			if err != nil {
				return fmt.Errorf("remote filter %s: %w", name, err)
			}
			_, err = os.Stdout.Write(out)
			return err
		}
	}
	dir := filepath.Join(filepath.Dir(self), "programs", name)
	// A templated alias can never fall through to unrestricted local argv.
	if _, err := os.Stat(filepath.Join(dir, "filter.args")); !os.IsNotExist(err) {
		return errors.New("this signed filter requires an explicit -nul-filter route")
	}
	data, err := os.ReadFile(filepath.Join(dir, "paths.txt"))
	if err != nil {
		return err
	}
	args, err := toolArgs(os.Args[1:], strings.Fields(string(data)), os.Getenv("CHICKEN_NUL"))
	if err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(dir, name), args...)
	cmd.Env, err = toolEnvironment(dir, os.Getenv("CHICKEN_NUL"))
	if err != nil {
		return err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

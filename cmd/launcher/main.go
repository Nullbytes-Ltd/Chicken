// The launcher is installed inside the compiler image. Cargo and Ninja invoke
// it only within the initiator's project sandbox. It has no TLS credentials.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/relay"
)

func main() {
	if filepath.Base(os.Args[0]) == "chicken-rust-link.exe" {
		bin := filepath.Join(os.Getenv("CHICKEN_SDK"), "bin")
		lib := filepath.Join(os.Getenv("CHICKEN_SDK"), "lib", "rustlib", "x86_64-pc-windows-gnu", "lib", "self-contained")
		args := append([]string{"-no-canonical-prefixes", "--ld-path=" + filepath.Join(bin, "ld.lld.exe"), "-L" + lib}, os.Args[1:]...)
		if err := local(filepath.Join(bin, "clang.exe"), args); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "missing compiler")
		os.Exit(1)
	}
	compiler, args := os.Args[1], os.Args[2:]
	var done bool
	var err error
	switch name := strings.TrimSuffix(filepath.Base(compiler), ".exe"); {
	case compiler == "--download":
		done, err = true, download(args)
	case name == "rustc":
		done, err = rust(compiler, args)
	case name == "clang" || strings.HasPrefix(name, "clang-"):
		done, err = clang(compiler, args, false)
	case name == "clang++" || strings.HasPrefix(name, "clang++-"):
		done, err = clang(compiler, args, true)
	}
	if err == nil && !done {
		err = local(compiler, args)
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "chicken launcher:", err)
		os.Exit(1)
	}
}

func local(compiler string, args []string) error {
	cmd := exec.Command(compiler, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func dispatch(j job.Job, out string) (bool, error) {
	if err := j.Validate(false); err != nil {
		return false, err
	}
	b, err := json.Marshal(j)
	if err != nil {
		return false, err
	}
	client := http.Client{Timeout: 340 * time.Second, Transport: &http.Transport{
		DialContext: relay.Dial,
	}}
	res, err := client.Post("http://chicken/compile", "application/json", bytes.NewReader(b))
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNoContent {
		return false, nil
	}
	if res.StatusCode != http.StatusOK {
		return false, fmt.Errorf("relay rejected %s (%d)", j.Input.Name, res.StatusCode)
	}
	raw, err := job.Read(res.Body, 12<<20)
	var result job.Result
	if err != nil || job.Decode(raw, &result) != nil {
		return false, errors.New("invalid compiler reply")
	}
	if result.Error != "" {
		return false, errors.New(result.Error)
	}
	if len(result.Data) == 0 || len(result.Data) > job.MaxObject {
		return false, errors.New("invalid compiler artifact")
	}
	return true, os.WriteFile(out, result.Data, 0600)
}

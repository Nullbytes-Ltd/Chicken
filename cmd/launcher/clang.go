package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

type clangPlan struct {
	preprocess []string
	flags      []string
	out        string
}

// Expand headers, defines and generated files locally. Preserve Ninja's
// original dependency-file flags. Unknown options use the native invocation
// locally instead of silently changing code generation on a worker.
func planClang(args []string) (clangPlan, bool) {
	var plan clangPlan
	sources := 0
	compile := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case runtime.GOOS == "darwin" && arg == "-stdlib=libc++":
			// Preprocess against the native Apple SDK. The compiler on the
			// other Mac uses the same standard library by default.
		case runtime.GOOS == "darwin" && arg == "-isysroot":
			// Use the initiating SDK only for preprocessing. The matching
			// worker gets its own absolute SDK path from the signed bundle.
			if i+1 == len(args) || args[i+1] != os.Getenv("SDKROOT") {
				return plan, false
			}
			plan.preprocess = append(plan.preprocess, arg)
			i++
			arg = args[i]
		case runtime.GOOS == "darwin" && arg == "-arch":
			arch := map[string]string{"amd64": "x86_64", "arm64": "arm64"}[runtime.GOARCH]
			if i+1 == len(args) || args[i+1] != arch {
				return plan, false
			}
			plan.preprocess = append(plan.preprocess, arg)
			i++
			arg = args[i]
		case arg == "-c":
			compile = true
			continue
		case arg == "-o":
			if i+1 == len(args) || plan.out != "" {
				return plan, false
			}
			i++
			plan.out = args[i]
			continue
		case arg == "-MD" || arg == "-MMD" || arg == "-MP":
		case arg == "-MT" || arg == "-MF" || arg == "-MQ" || arg == "-D" || arg == "-U" || arg == "-I" || arg == "-isystem" || arg == "-include" || arg == "-iquote":
			if i+1 == len(args) {
				return plan, false
			}
			plan.preprocess = append(plan.preprocess, arg)
			i++
			arg = args[i]
		case strings.HasPrefix(arg, "-D") || strings.HasPrefix(arg, "-U") || strings.HasPrefix(arg, "-I"):
		case job.ClangOption(arg):
			plan.flags = append(plan.flags, arg)
		default:
			if strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "@") {
				return plan, false
			}
			switch filepath.Ext(arg) {
			case ".c", ".cc", ".cpp", ".cxx", ".C":
				sources++
			default:
				return plan, false
			}
		}
		plan.preprocess = append(plan.preprocess, arg)
	}
	plan.preprocess = append(plan.preprocess, "-E", "-o", "-")
	return plan, compile && sources == 1 && plan.out != "" && plan.out != "-" && len(plan.flags) <= 64
}

func clang(compiler string, args []string, cpp bool) (bool, error) {
	plan, ok := planClang(args)
	if !ok {
		return false, nil
	}
	cmd := exec.Command(compiler, plan.preprocess...)
	cmd.Stdin = os.Stdin
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false, err
	}
	if err = cmd.Start(); err != nil {
		return false, err
	}
	data, readErr := job.Read(stdout, job.MaxInput)
	if readErr != nil {
		stdout.Close()
	}
	err = cmd.Wait()
	if readErr != nil {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	j := job.Job{Kind: job.PreC, Input: job.File{Name: "unit.i", Data: data}, Flags: plan.flags}
	if cpp {
		j.Kind = job.PreCPP
		j.Input.Name = "unit.ii"
	}
	return dispatch(j, plan.out)
}

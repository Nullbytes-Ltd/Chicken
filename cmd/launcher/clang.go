package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/relay"
)

// Cargo build scripts expect CC and CXX to behave like Clang. Use the
// sandbox's actual driver for probes, preprocessing and local fallbacks.
// Never consult CC/CXX here: they point back to this launcher.
func cargoCompiler(exe string) (string, bool) {
	name, ok := strings.CutPrefix(strings.TrimSuffix(filepath.Base(exe), ".exe"), "chicken-")
	if !ok || (name != "clang" && name != "clang++") {
		return "", false
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(os.Getenv("CHICKEN_SDK"), "bin", name+".exe"), true
	}
	return "/usr/local/bin/" + name, true
}

// cc-rs repeats the native target on the command line. The matching
// worker already defaults to this ABI. Other targets stay local.
func nativeTarget(arg string) bool {
	if arg == "-m64" && runtime.GOARCH == "amd64" {
		return true
	}
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	if arch == "" {
		return false
	}
	switch runtime.GOOS {
	case "linux":
		return arg == "--target="+arch+"-unknown-linux-gnu" || arg == "--target="+arch+"-pc-linux-gnu"
	case "windows":
		return arg == "--target="+arch+"-pc-windows-gnu" || arg == "--target="+arch+"-w64-windows-gnu"
	}
	return false
}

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
		case nativeTarget(arg) && os.Getenv("HOST") != "" && os.Getenv("HOST") == os.Getenv("TARGET"):
			// Preprocessing only. Do not send target selection to a worker.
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
	if _, cargo := cargoCompiler(os.Args[0]); cargo {
		// Compiler detection and cc-rs option checks stay on the initiator.
		for _, arg := range args {
			switch filepath.Base(arg) {
			case "flag_check.c", "flag_check.cpp", "flag_check":
				return false, nil
			}
		}
	}
	plan, ok := planClang(args)
	if !ok {
		return false, nil
	}
	cmd := exec.Command(compiler, plan.preprocess...)
	cmd.Stdin = os.Stdin
	cmd.Stderr = os.Stderr
	j, ok, err := relay.Preprocess(context.Background(), cmd, cpp, plan.flags)
	if err != nil || !ok {
		return false, err
	}
	defer j.Close()
	return dispatch(j.Job, plan.out)
}

package job

import (
	"errors"
	"regexp"
	"strings"
)

// These are the compiler operations available to a project launcher. An agent
// never receives a manifest, an executable, a shell command or a build tree.
const (
	PreC        = "clang-i"
	PreCPP      = "clang-ii"
	CargoLib    = "cargo-rlib"
	RelayDir    = "/run/chicken"
	RelaySocket = RelayDir + "/compile.sock"
)

var (
	clangOption = regexp.MustCompile(`^-(O[0-3szg]|Ofast|g([0-3]|line-tables-only|dwarf-[2345])?|mno-omit-leaf-frame-pointer|f(no-)?(PIC|pic|PIE|pie|exceptions|rtti|omit-frame-pointer|function-sections|data-sections|strict-aliasing|fast-math|common|stack-protector(-strong|-all)?|unwind-tables|asynchronous-unwind-tables|visibility-inlines-hidden|signed-char|unsigned-char)|fvisibility=(hidden|default|protected)|pthread|W(no-)?[a-zA-Z0-9_-]+|Werror=[a-zA-Z0-9_-]+|pedantic(-errors)?|w|std=(c|gnu)(\+\+)?(89|90|99|03|11|14|17|18|20|23|2a|2b|2c|2x|26|98))$`)
	rustOption  = regexp.MustCompile(`^(-C(metadata=[0-9a-f]{1,32}|opt-level=[0-3sz]|embed-bitcode=(yes|no)|debuginfo=[012]|strip=(none|debuginfo|symbols)|debug-assertions=(yes|no)|overflow-checks=(yes|no)|panic=(abort|unwind)|codegen-units=[1-9][0-9]{0,2})|--cfg=feature="[a-zA-Z0-9_.+-]+")$`)
	crateName   = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,127}$`)
)

func ClangOption(arg string) bool { return len(arg) <= 256 && clangOption.MatchString(arg) }
func RustOption(arg string) bool {
	return arg == "-Csplit-debuginfo=unpacked" || len(arg) <= 256 && rustOption.MatchString(arg)
}
func (j Job) IsUnit() bool { return j.Kind == PreC || j.Kind == PreCPP || j.Kind == CargoLib }

func (j Job) validateUnit() error {
	if (j.stream == nil && (j.Size() > MaxInput || len(j.Input.Data) == 0)) || len(j.Flags) > 64 {
		return errors.New("invalid compiler unit size")
	}
	if j.Kind == CargoLib {
		if !crateName.MatchString(j.CrateName) {
			return errors.New("invalid crate name")
		}
		switch j.Edition {
		case "2015", "2018", "2021", "2024":
		default:
			return errors.New("invalid edition")
		}
		for _, arg := range j.Flags {
			if !RustOption(arg) {
				return errors.New("unsupported Rust option")
			}
		}
		names := map[string]bool{}
		for _, f := range append([]File{j.Input}, j.Files...) {
			if !SafePath(f.Name) || strings.HasPrefix(f.Name, "-") || strings.HasPrefix(f.Name, "@") || !strings.HasSuffix(f.Name, ".rs") || names[f.Name] {
				return errors.New("invalid crate source path")
			}
			names[f.Name] = true
		}
		return nil
	}
	if len(j.Files) != 0 || j.CrateName != "" || j.Edition != "" || j.Input.Name != map[string]string{PreC: "unit.i", PreCPP: "unit.ii"}[j.Kind] {
		return errors.New("invalid preprocessed unit")
	}
	for _, arg := range j.Flags {
		if !ClangOption(arg) {
			return errors.New("unsupported Clang option")
		}
	}
	return nil
}

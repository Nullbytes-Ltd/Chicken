package job

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
)

const (
	Cargo           = "cargo"
	CMake           = "cmake"
	MaxProject      = 24 << 20
	MaxProjectFiles = 8192
)

type Options struct {
	Target           string   `json:"target,omitempty"`
	Package          string   `json:"package,omitempty"`
	Features         string   `json:"features,omitempty"`
	Library          bool     `json:"library,omitempty"`
	Release          bool     `json:"release,omitempty"`
	Defines          []string `json:"defines,omitempty"`
	Jobs             int      `json:"jobs"`
	RequireNativeNUL bool     `json:"require_native_nul,omitempty"`
}

func (j Job) IsProject() bool { return j.Kind == Cargo || j.Kind == CMake }
func Manifest(kind string) string {
	switch kind {
	case Cargo:
		return "Cargo.toml"
	case CMake:
		return "CMakeLists.txt"
	}
	return ""
}

var (
	targetName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.+-]{0,127}$`)
	features   = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_/.,+-]{0,511}$`)
	definition = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*=[^\x00\r\n]{0,512}$`)
)

func (j Job) validateProject() error {
	o := j.Project
	if o.Jobs < 1 || o.Jobs > 16 {
		return errors.New("supply 1 to 16 worker lanes")
	}
	if j.Input.Name != "" || len(j.Input.Data) != 0 || len(j.Files) > MaxProjectFiles || j.Size() > MaxProject {
		return errors.New("invalid or oversized project")
	}
	if o.Target != "" && !targetName.MatchString(o.Target) {
		return errors.New("invalid target")
	}
	if j.Kind == Cargo {
		if len(o.Defines) > 0 || o.Library && o.Target != "" || o.Package != "" && !targetName.MatchString(o.Package) || o.Features != "" && !features.MatchString(o.Features) {
			return errors.New("invalid Cargo options, use -target for a binary or -lib for a library")
		}
	} else {
		if o.Package != "" || o.Features != "" || o.Library || len(o.Defines) > 64 {
			return errors.New("invalid CMake options")
		}
		for _, d := range o.Defines {
			if !definition.MatchString(d) {
				return fmt.Errorf("invalid CMake definition %q, use -D NAME=value", d)
			}
		}
	}
	seen := make(map[string]bool, len(j.Files))
	for _, f := range j.Files {
		if !SafePath(f.Name) || seen[f.Name] {
			return fmt.Errorf("invalid or duplicate project path %q", f.Name)
		}
		seen[f.Name] = true
	}
	if !seen[Manifest(j.Kind)] {
		return fmt.Errorf("missing %s at the project root", Manifest(j.Kind))
	}
	return nil
}

// SafePath accepts relative paths within a newly created, empty sandbox tree.
func SafePath(name string) bool {
	return name != "." && fs.ValidPath(name) && len(name) <= 512 && !strings.ContainsAny(name, "\\\x00\n\r:")
}

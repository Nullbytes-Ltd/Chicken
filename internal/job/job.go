// Package job defines the only operations understood by the sandbox.
package job

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

const (
	MaxInput  = 2 << 20
	MaxObject = 8 << 20
	MaxLink   = 32 << 20
	MaxFiles  = 64
	MaxWire   = 3 << 20
	MaxLog    = 16 << 10
	C         = "c"
	CPP       = "cpp"
	Lib       = "rust-lib"
	Entry     = "rust-entry"
	Link      = "link"
	RustLink  = "rust-link"
	RustStart = "rust-start"
)

type File struct {
	Name       string `json:"name"`
	Data       []byte `json:"data"`
	Executable bool   `json:"executable,omitempty"`
}

type Job struct {
	// A large source is a single-use reader. JSON cannot set it.
	stream    *unitStream
	Kind      string   `json:"kind"`
	Input     File     `json:"input"`
	Files     []File   `json:"files,omitempty"`
	Project   *Options `json:"project,omitempty"`
	Flags     []string `json:"flags,omitempty"`
	CrateName string   `json:"crate_name,omitempty"`
	Edition   string   `json:"edition,omitempty"`
}

type Request struct {
	Offer string `json:"offer"`
	Image string `json:"image"`
	Job   Job    `json:"job"`
}

type Result struct {
	Data    []byte `json:"data,omitempty"`
	Credits int64  `json:"credits"`
	Error   string `json:"error,omitempty"`
}

func Decode(data []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return err
	}
	if len(bytes.TrimSpace(data[d.InputOffset():])) != 0 {
		return errors.New("trailing data")
	}
	return nil
}

func Read(r io.Reader, limit int) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if len(b) > limit {
		return nil, errors.New("size limit exceeded")
	}
	return b, err
}

var (
	filterName = regexp.MustCompile(`^[a-z0-9][a-z0-9_+-]{0,62}$`)
	filterPin  = regexp.MustCompile(`^[a-f0-9]{64}$`)

	cName    = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,80}\.c$`)
	cppName  = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,80}\.(cpp|cc|cxx)$`)
	header   = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,80}\.(h|hh|hpp|hxx)$`)
	rustName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,62}\.rs$`)
	object   = regexp.MustCompile(`^unit[0-9]{1,3}\.o$`)
	rlib     = regexp.MustCompile(`^lib[a-zA-Z][a-zA-Z0-9_]{0,62}\.rlib$`)
)

func Header(name string) bool { return header.MatchString(name) }

func FilterName(name string) bool { return filterName.MatchString(name) }

// The v2 binary transport also carries v3 operations. Old peers never
// advertise these operations and cannot interpret them as a single file.
func BinaryFilter(kind string) bool {
	return strings.HasPrefix(kind, "nul-filter-v2:") || strings.HasPrefix(kind, "nul-filter-v3:")
}

func NULFilter(kind string) (name, pin string, ok bool) {
	version, id, _ := strings.Cut(kind, ":")
	name, id, _ = strings.Cut(id, ":")
	pin, rest, more := strings.Cut(id, ":")
	if !FilterName(name) || !filterPin.MatchString(pin) {
		return "", "", false
	}
	switch version {
	case "nul-filter-v1":
		ok = !more
	case "nul-filter-v2":
		ok = filterPin.MatchString(rest)
	case "nul-filter-v3":
		template, counts, _ := strings.Cut(rest, ":")
		ok = filterPin.MatchString(template) && len(counts) == 3 && counts[1] == 'x' &&
			counts[0] >= '1' && counts[0] <= '0'+MaxFilterFiles && counts[2] >= '1' && counts[2] <= '0'+MaxFilterFiles
	}
	if !ok {
		return "", "", false
	}
	return name, pin, true
}

// FilterCounts is fixed by the owner's registration, never by the payload.
func FilterCounts(kind string) (inputs, outputs int) {
	if !strings.HasPrefix(kind, "nul-filter-v3:") {
		return 0, 0
	}
	if _, _, ok := NULFilter(kind); !ok {
		return 0, 0
	}
	return int(kind[len(kind)-3] - '0'), int(kind[len(kind)-1] - '0')
}

func (j Job) Size() int {
	n := len(j.Input.Data)
	if j.stream != nil {
		n += j.stream.size
	}
	for _, f := range j.Files {
		n += len(f.Data)
	}
	return n
}

// Validate allows projects and links only on the initiating machine. All
// distributed compiler options and source paths have narrow allowlists.
func (j Job) Validate(local bool) error {
	if BinaryFilter(j.Kind) {
		_, _, ok := NULFilter(j.Kind)
		if !ok || j.stream == nil || j.stream.r == nil || j.stream.size < 1 || j.stream.size > MaxFilter ||
			j.stream.output < 1 || j.stream.output > MaxFilter || j.Input.Name != "" || j.Input.Executable ||
			len(j.Input.Data) != 0 || len(j.Files) != 0 || j.Project != nil || len(j.Flags) != 0 ||
			j.CrateName != "" || j.Edition != "" {
			return errors.New("invalid signed filter stream")
		}
		if n, m := FilterCounts(j.Kind); n > 0 && (j.stream.size < 5*n || j.stream.output < 5*m) {
			return errors.New("filter budget cannot hold all required files")
		}
		return nil
	}
	if j.stream != nil && (j.Kind != PreC && j.Kind != PreCPP || j.stream.r == nil ||
		j.stream.size <= MaxInput || j.stream.size > MaxPreprocessed || len(j.Input.Data) != 0) {
		return errors.New("invalid preprocessed stream")
	}
	if j.Input.Executable {
		return errors.New("invalid executable input")
	}
	if !j.IsUnit() && (len(j.Flags) > 0 || j.CrateName != "" || j.Edition != "") {
		return errors.New("unexpected compiler options")
	}
	if j.IsProject() || j.Project != nil {
		if !local || !j.IsProject() || j.Project == nil {
			return errors.New("project builds are local only")
		}
		return j.validateProject()
	}
	if len(j.Files) > MaxFiles {
		return errors.New("too many files")
	}
	for _, f := range j.Files {
		if f.Executable {
			return errors.New("executable files are restricted to local projects")
		}
	}
	if j.IsUnit() {
		return j.validateUnit()
	}
	if _, _, ok := NULFilter(j.Kind); ok {
		if j.Input.Name != "stdin" || len(j.Input.Data) == 0 || len(j.Input.Data) > MaxInput || len(j.Files) != 0 {
			return errors.New("expected one bounded NUL filter input on stdin")
		}
		return nil
	}
	max := MaxInput
	var primary, extra *regexp.Regexp
	switch j.Kind {
	case C:
		primary, extra = cName, header
	case CPP:
		primary, extra = cppName, header
	case Lib, Entry:
		primary = rustName
	case Link, RustLink, RustStart:
		if !local {
			return errors.New("remote linking is disabled")
		}
		max = MaxLink
		if len(j.Files) == 0 {
			return errors.New("missing inputs for linker")
		}
		switch j.Kind {
		case Link:
			extra = object
		case RustLink:
			primary, extra = rustName, rlib
		case RustStart:
			extra = rlib
			if len(j.Files) != 1 || j.Files[0].Name != "libchicken_entry.rlib" {
				return errors.New("invalid entry crate")
			}
		}
	default:
		return errors.New("unknown operation")
	}
	if j.Size() > max {
		return fmt.Errorf("job exceeds %d bytes", max)
	}
	if primary == nil {
		if j.Input.Name != "" || len(j.Input.Data) != 0 {
			return errors.New("unexpected source")
		}
	} else if !primary.MatchString(j.Input.Name) || len(j.Input.Data) > MaxInput {
		return errors.New("invalid source name or size")
	}
	seen := map[string]bool{}
	for _, f := range j.Files {
		if extra == nil || !extra.MatchString(f.Name) || seen[f.Name] || len(f.Data) > MaxObject {
			return errors.New("invalid or duplicate auxiliary file")
		}
		seen[f.Name] = true
	}
	return nil
}

func Crate(name string) string { return strings.TrimSuffix(name, ".rs") }

func (j Job) OutputLimit() int {
	if BinaryFilter(j.Kind) && j.stream != nil {
		return j.stream.output
	}
	switch j.Kind {
	case Link, RustLink, RustStart, Cargo, CMake:
		return MaxLink
	}
	return MaxObject
}

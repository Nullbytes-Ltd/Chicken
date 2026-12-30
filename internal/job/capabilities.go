package job

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// Capabilities describe a specific host and immutable toolchain. A declaration
// is authenticated by mTLS, not a proof of honest operation by the host.
type Capabilities struct {
	Protocol        int      `json:"protocol"`
	Host            string   `json:"host"`
	Backend         string   `json:"backend"`
	Image           string   `json:"image"`
	Mode            string   `json:"mode"`
	Memory          string   `json:"memory"`
	Filesystem      bool     `json:"filesystem"`
	Offline         bool     `json:"offline"`
	CPUCap          bool     `json:"cpu_cap"`
	ProcessCap      bool     `json:"process_cap"`
	KillTree        bool     `json:"kill_tree"`
	Deadline        bool     `json:"deadline"`
	Operations      []string `json:"operations"`
	MaxPreprocessed int      `json:"max_preprocessed_bytes,omitempty"`
	MaxFilter       int      `json:"max_filter_bytes,omitempty"`
	WindowsNUL      string   `json:"windows_nul,omitempty"`
}

func (c Capabilities) Check(image, kind string) error {
	return c.CheckFor("strict", image, kind)
}

// A native-only project requires this property on the initiator itself.
func (c Capabilities) CheckNativeNUL() error {
	if c.Backend != "windows-lpac" || c.Mode != "strict" || c.WindowsNUL != "native" {
		return errors.New("this project requires native Windows NUL access inside Strict LPAC. Check chicken capabilities on the initiating host")
	}
	return nil
}

// The caller supplies the local owner's decision. A peer can never select it.
func (c Capabilities) CheckFor(mode, image, kind string) error {
	if c.MaxFilter < 0 || c.MaxFilter > MaxFilter || BinaryFilter(kind) && c.MaxFilter == 0 {
		return errors.New("invalid or missing signed filter budget")
	}
	if c.MaxPreprocessed != 0 && (c.MaxPreprocessed < MaxInput || c.MaxPreprocessed > MaxPreprocessed) {
		return errors.New("invalid preprocessed input limit")
	}
	if c.Protocol != 1 || c.Host == "" || c.Backend == "" || !c.Filesystem || !c.Offline || !c.Deadline {
		return errors.New("worker lacks required isolation or deadline")
	}
	switch c.Mode {
	case "strict":
		if !c.CPUCap || !c.ProcessCap || !c.KillTree || (c.Memory != "cgroup-v2" && c.Memory != "job-commit") || c.Backend == "macos-xpc" {
			return errors.New("worker lacks required strict resource controls")
		}
	case "trusted":
		if mode != "trusted" || c.Backend != "macos-xpc" || (c.Host != "darwin-arm64" && c.Host != "darwin-amd64") || c.Memory != "sampled-rss" || c.CPUCap || c.ProcessCap || c.KillTree {
			return errors.New("Strict requires hard process-tree resource limits. Native macOS requires explicit owner approval via chicken trust -accept-best-effort-limits")
		}
	default:
		return errors.New("unknown worker isolation mode")
	}
	if image == "" || image != c.Image {
		return errors.New("toolchain mismatch")
	}
	if _, _, ok := NULFilter(kind); ok {
		if mode != "strict" || (c.Host != "windows-amd64" && c.Host != "windows-arm64") ||
			c.Memory != "job-commit" || c.CheckNativeNUL() != nil {
			return errors.New("signed NUL filter requires a Strict Windows LPAC worker with native NUL")
		}
	}
	if len(c.Operations) == 0 || kind != "" && !slices.Contains(c.Operations, kind) {
		return fmt.Errorf("unsupported operation %q", kind)
	}
	return nil
}

// Bind each request to the exact offer it accepted, including after a restart.
func (c Capabilities) Digest() string {
	data, _ := json.Marshal(c)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

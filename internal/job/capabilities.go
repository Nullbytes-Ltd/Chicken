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
	Protocol   int      `json:"protocol"`
	Host       string   `json:"host"`
	Backend    string   `json:"backend"`
	Image      string   `json:"image"`
	Mode       string   `json:"mode"`
	Memory     string   `json:"memory"`
	Filesystem bool     `json:"filesystem"`
	Offline    bool     `json:"offline"`
	CPUCap     bool     `json:"cpu_cap"`
	ProcessCap bool     `json:"process_cap"`
	KillTree   bool     `json:"kill_tree"`
	Deadline   bool     `json:"deadline"`
	Operations []string `json:"operations"`
}

func (c Capabilities) Check(image, kind string) error {
	if c.Protocol != 1 || c.Mode != "strict" || c.Host == "" || c.Backend == "" || !c.Filesystem || !c.Offline || !c.CPUCap ||
		!c.ProcessCap || !c.KillTree || !c.Deadline || (c.Memory != "cgroup-v2" && c.Memory != "job-commit") {
		return errors.New("worker lacks required strict isolation or resource controls")
	}
	if image == "" || image != c.Image {
		return errors.New("toolchain mismatch")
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

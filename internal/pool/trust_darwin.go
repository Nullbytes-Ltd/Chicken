package pool

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

const approvalName = "trusted-v1"

var errConsent = errors.New("macOS Trusted approval missing, revoked or invalid for this account and host policy")

// Only a private directory belonging to this real, non-root user is eligible.
// Bind approval to the local directory identity as well as policy and UID.
func owned(dir string, directory bool) (*syscall.Stat_t, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	st := info.Sys().(*syscall.Stat_t)
	if os.Getuid() < 1 || os.Getuid() != os.Geteuid() || st.Uid != uint32(os.Getuid()) || info.Mode().Perm()&0077 != 0 ||
		(directory && !info.IsDir()) || (!directory && (!info.Mode().IsRegular() || st.Nlink != 1)) {
		return nil, errConsent
	}
	return st, nil
}

func approval(dir string, policy Policy) ([]byte, error) {
	st, err := owned(dir, true)
	if err != nil {
		return nil, err
	}
	if _, err = owned(filepath.Join(dir, "host.json"), false); err != nil {
		return nil, err
	}
	body, err := json.Marshal(policy)
	if err != nil {
		return nil, err
	}
	return []byte(fmt.Sprintf("Chicken Trusted v1 uid=%d dev=%d ino=%d policy=%x\n", st.Uid, st.Dev, st.Ino, sha256.Sum256(body))), nil
}

func SetTrusted(dir string, enable bool) error {
	if _, err := owned(dir, true); err != nil {
		return err
	}
	path := filepath.Join(dir, approvalName)
	if !enable {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	p, err := readPolicy(dir)
	if err != nil {
		return err
	}
	data, err := approval(dir, p.Policy)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".approval-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func loadApproval(p *Pool) {
	v := p.Policy
	v.Mode = "trusted"
	v.approvalDir = p.Dir
	if checkApproval(v) == nil {
		p.Policy = v
	}
}

func checkApproval(v Policy) error {
	dir := v.approvalDir
	if dir == "" {
		return errConsent
	}
	path := filepath.Join(dir, approvalName)
	st, err := owned(path, false)
	if err != nil {
		return errConsent
	}
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return errConsent
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Sys().(*syscall.Stat_t).Ino != st.Ino || !info.Mode().IsRegular() {
		return errConsent
	}
	current, err := readPolicy(dir)
	v.Mode = "strict"
	v.approvalDir = ""
	if err != nil || v != current.Policy {
		return errConsent
	}
	want, err := approval(dir, current.Policy)
	if err != nil {
		return errConsent
	}
	got, err := io.ReadAll(io.LimitReader(f, 512))
	if err != nil || !bytes.Equal(got, want) {
		return errConsent
	}
	return nil
}

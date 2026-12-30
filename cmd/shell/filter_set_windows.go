package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/relay"
	"github.com/Nullbytes-Ltd/Chicken/internal/winfilter"
	"golang.org/x/sys/windows"
)

func (c *batchCopies) runFilterSet(kind string, template, args []string, limit int) error {
	inputs, outputs, err := c.filterSetPaths(template, args)
	if err != nil {
		return err
	}
	src, err := winfilter.OpenFiles(inputs, limit)
	if err != nil {
		return err
	}
	defer src.Close()
	j, err := job.StreamFilter(kind, src.Size, limit, src)
	if err != nil {
		return err
	}
	data, err := relay.Compile(context.Background(), j)
	if err != nil {
		return fmt.Errorf("remote filter: %w", err)
	}
	parts, err := job.FilterOutputs(kind, data)
	if err != nil {
		return err
	}
	return publishFilterSet(outputs, parts)
}

// Resolve and pin every parent before dispatch. Compare both Windows
// spellings and file identities (including short-name aliases).
func (c *batchCopies) filterSetPaths(template, args []string) ([]string, []filterTarget, error) {
	in, out, err := winfilter.Slots(template)
	if err != nil || len(template) != len(args) {
		return nil, nil, errors.New("invalid filter argument list")
	}
	flexible := make([]bool, len(template))
	for _, pos := range in {
		flexible[pos] = true
	}
	for _, pos := range out {
		flexible[pos] = true
	}
	for i, token := range template {
		if !flexible[i] && token != args[i] {
			return nil, nil, errors.New("arguments do not match the approved filter template")
		}
	}
	var checked []filterTarget
	var inputs []string
	var outputs []filterTarget
	for i, pos := range append(in, out...) {
		path, err := c.filterPath(args[pos])
		if err != nil {
			return nil, nil, err
		}
		info, err := filterInfo(path)
		if err != nil {
			return nil, nil, err
		}
		target := filterTarget{path: path, original: info}
		for _, prior := range checked {
			if strings.EqualFold(path, prior.path) || info != nil && prior.original != nil && os.SameFile(info, prior.original) {
				return nil, nil, errors.New("all signed filter paths must be distinct")
			}
		}
		checked = append(checked, target)
		if i < len(in) {
			if info == nil {
				return nil, nil, fmt.Errorf("missing filter input %d", i+1)
			}
			inputs = append(inputs, path)
		} else {
			outputs = append(outputs, target)
		}
	}
	return inputs, outputs, nil
}

func filterInfo(path string) (os.FileInfo, error) {
	f, err := winfilter.ReadRegular(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

type filterTarget struct {
	path     string
	original os.FileInfo
}

func moveFilterFile(src, dst string) error {
	a, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	b, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	// No replacement and no cross-volume copy.
	return windows.MoveFileEx(a, b, 0)
}

// Stage every sibling before changing any target. Keep the originals
// until all renames succeed. If rollback itself fails, preserve backups
// inside this disposable project and fail the invocation.
func publishFilterSet(targets []filterTarget, parts [][]byte) (err error) {
	if len(targets) == 0 || len(targets) != len(parts) {
		return errors.New("incomplete filter result set")
	}
	type pending struct {
		dir, next, old   string
		saved, installed bool
		lock             batchCopies
	}
	files := make([]pending, len(parts))
	defer func() {
		for i := len(files) - 1; i >= 0; i-- {
			p := files[i]
			if p.dir == "" {
				continue
			}
			if err != nil {
				if p.installed {
					err = errors.Join(err, moveFilterFile(targets[i].path, p.next))
				}
				if p.saved {
					err = errors.Join(err, moveFilterFile(p.old, targets[i].path))
				}
			} else if p.saved {
				os.Remove(p.old)
			}
			if p.next != "" {
				os.Remove(p.next)
			}
			p.lock.close()
			os.Remove(p.dir)
		}
	}()
	for i, target := range targets {
		p := &files[i]
		p.dir, err = os.MkdirTemp(filepath.Dir(target.path), ".chicken-filter-*")
		if err != nil {
			return err
		}
		// Its parent is already pinned for this entire invocation.
		p.lock.root = p.dir
		if err = p.lock.pin(p.dir); err != nil {
			return err
		}
		p.next, p.old = filepath.Join(p.dir, "new"), filepath.Join(p.dir, "old")
		f, e := os.OpenFile(p.next, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		_, e = f.Write(parts[i])
		if err = errors.Join(e, f.Close()); err != nil {
			return err
		}
	}
	for i, target := range targets {
		if target.original == nil {
			continue
		}
		now, e := filterInfo(target.path)
		if e != nil {
			return e
		}
		if now == nil || !os.SameFile(now, target.original) || now.Size() != target.original.Size() || !now.ModTime().Equal(target.original.ModTime()) {
			return errors.New("filter output changed during execution")
		}
		if err = moveFilterFile(target.path, files[i].old); err != nil {
			return err
		}
		files[i].saved = true
	}
	for i, target := range targets {
		if err = moveFilterFile(files[i].next, target.path); err != nil {
			return err
		}
		files[i].installed = true
	}
	return nil
}

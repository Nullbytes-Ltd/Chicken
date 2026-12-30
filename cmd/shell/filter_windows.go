package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/relay"
	"github.com/Nullbytes-Ltd/Chicken/internal/winfilter"
)

func matchFilterArgs(template, args []string) (input, output string, err error) {
	mismatch := errors.New("arguments do not match the approved filter template")
	if len(template) != len(args) {
		return "", "", mismatch
	}
	for i, token := range template {
		if args[i] == "" {
			return "", "", mismatch
		}
		switch token {
		case "{input}":
			input = args[i]
		case "{output}":
			output = args[i]
		default:
			if args[i] != token {
				return "", "", mismatch
			}
		}
	}
	return input, output, nil
}

// Bound concurrent stdin staging independently of the number of callers
// and aliases. Exclusive creation also rejects preexisting links.
func stageFilter(root string) (*os.File, error) {
	for _, name := range []string{"filter-in-0.tmp", "filter-in-1.tmp"} {
		f, err := os.OpenFile(filepath.Join(root, name), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if !os.IsExist(err) {
			return f, err
		}
	}
	return nil, errors.New("signed filter staging slots busy")
}

// Reject reserved device aliases independently of the Windows version.
var devicePart = regexp.MustCompile(`(?i)^(con|prn|aux|nul|conin\$|conout\$|com[0-9¹²³]|lpt[0-9¹²³]) *(?:\.|$)`)

// The launcher resolves paths under the initiating job's workspace. The
// project relay and remote worker only ever see the operation and data.
func (c *batchCopies) filterPath(raw string) (string, error) {
	bad := errors.New("expected a local file inside this project workspace")
	raw = filepath.FromSlash(raw)
	if len(raw) > 1024 || strings.HasPrefix(raw, `\\`) || !filepath.IsAbs(raw) && !filepath.IsLocal(raw) {
		return "", bad
	}
	for _, part := range strings.Split(strings.TrimPrefix(raw, filepath.VolumeName(raw)), `\`) {
		if devicePart.MatchString(part) || part != "." && strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || strings.ContainsAny(part, `:<>"|?*`) {
			return "", bad
		}
	}
	path, err := filepath.Abs(raw)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(c.root, path)
	if err != nil || rel == "." || !filepath.IsLocal(rel) || strings.Count(rel, `\`) >= 128 {
		return "", bad
	}
	if err := c.pin(filepath.Dir(path)); err != nil {
		return "", err
	}
	return path, nil
}

func runFileFilter(dir, alias, kind string, args []string) error {
	registered, template, err := winfilter.Profile(dir, alias)
	if err != nil || registered != kind {
		return errors.New("signed filter profile mismatch")
	}
	limit, err := strconv.Atoi(os.Getenv("CHICKEN_FILTER_LIMIT"))
	if err != nil || limit < 1 || limit > job.MaxFilter {
		return errors.New("invalid filter budget")
	}
	c := batchCopies{root: filepath.Clean(os.Getenv("CHICKEN_SCRATCH"))}
	defer c.close()
	if !filepath.IsAbs(c.root) || !runnerName.MatchString(filepath.Base(c.root)) {
		return errors.New("invalid filter workspace")
	}
	if err := c.pin(c.root); err != nil {
		return err
	}
	if count, _ := job.FilterCounts(kind); count > 0 {
		return c.runFilterSet(kind, template, args, limit)
	}
	input, output, err := matchFilterArgs(template, args)
	if err != nil {
		return err
	}
	if input != "" {
		input, err = c.filterPath(input)
		if err != nil {
			return err
		}
	}
	if output != "" {
		output, err = c.filterPath(output)
		if err != nil {
			return err
		}
		if strings.EqualFold(input, output) {
			return errors.New("filter input and output must be distinct")
		}
		if dst, err := winfilter.ReadRegular(output); err == nil {
			dst.Close()
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	var src *os.File
	if input != "" {
		src, err = winfilter.ReadRegular(input)
		if err != nil {
			return err
		}
	} else {
		// Stdin may be a pipe. Bound staging before making any request.
		src, err = stageFilter(c.root)
		if err != nil {
			return err
		}
		defer os.Remove(src.Name())
		if _, err = io.Copy(src, io.LimitReader(os.Stdin, int64(limit)+1)); err == nil {
			_, err = src.Seek(0, io.SeekStart)
		}
		if err != nil {
			src.Close()
			return err
		}
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil || info.Size() < 1 || info.Size() > int64(limit) {
		return fmt.Errorf("invalid signed filter input size (limit %d)", limit)
	}
	j, err := job.StreamFilter(kind, int(info.Size()), limit, src)
	if err != nil {
		return err
	}
	data, err := relay.Compile(context.Background(), j)
	if err != nil {
		return fmt.Errorf("remote filter %s: %w", alias, err)
	}
	if output == "" {
		_, err = os.Stdout.Write(data)
		return err
	}
	// Publish only a fully received result, never a partial file.
	tmp, err := os.CreateTemp(filepath.Dir(output), "filter-out-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), output)
}

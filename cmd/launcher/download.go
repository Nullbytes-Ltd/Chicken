package main

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strings"

	"github.com/Nullbytes-Ltd/Chicken/internal/deps"
)

var githubArchive = regexp.MustCompile(`^https://github\.com/([\w.-]+/[\w.-]+)/archive/([\w.+/-]+)\.(tar\.gz|zip)$`)
var githubGit = regexp.MustCompile(`^https://github\.com/([\w.-]+/[\w.-]+)$`)

func archiveURL(raw, tag string) (string, error) {
	if tag != "" {
		repo := strings.TrimSuffix(raw, ".git")
		if m := githubGit.FindStringSubmatch(repo); m != nil {
			return "https://codeload.github.com/" + m[1] + "/tar.gz/" + tag, nil
		}
		if strings.HasPrefix(repo, "https://gitlab.com/") {
			return repo + "/-/archive/" + tag + "/source.tar.gz", nil
		}
		return "", errors.New("use a public HTTPS GitHub or GitLab repository with a GIT_TAG")
	}
	if m := githubArchive.FindStringSubmatch(raw); m != nil {
		return "https://codeload.github.com/" + m[1] + "/" + m[3] + "/" + m[2], nil
	}
	return raw, nil
}

func download(args []string) error {
	if len(args) != 3 {
		return errors.New("expected URL, archive path and optional tag")
	}
	raw, err := archiveURL(args[0], args[2])
	if err != nil {
		return err
	}
	f, err := os.Create(args[1])
	if err != nil {
		return err
	}
	if err = deps.Download(context.Background(), raw, f); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

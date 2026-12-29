package main

import "testing"

func TestGitArchives(t *testing.T) {
	for _, tc := range [][3]string{
		{"https://github.com/fmtlib/fmt.git", "11.1.4", "https://codeload.github.com/fmtlib/fmt/tar.gz/11.1.4"},
		{"https://github.com/fmtlib/fmt/archive/refs/tags/11.1.4.tar.gz", "", "https://codeload.github.com/fmtlib/fmt/tar.gz/refs/tags/11.1.4"},
		{"https://github.com/org/project/archive/v2.zip", "", "https://codeload.github.com/org/project/zip/v2"},
	} {
		got, err := archiveURL(tc[0], tc[1])
		if err != nil || got != tc[2] {
			t.Errorf("%v: %q %v", tc, got, err)
		}
	}
}

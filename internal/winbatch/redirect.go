// Package winbatch adapts literal stream paths without interpreting commands.
package winbatch

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

var endpoint = regexp.MustCompile(`^\\\\\.\\pipe\\LOCAL\\ck-[a-f0-9]{32}$`)

func ValidPipe(path string) bool { return endpoint.MatchString(path) }

func comment(line string) bool {
	line = strings.TrimLeft(line, " \t@")
	if strings.HasPrefix(line, ":") {
		return true
	}
	return len(line) >= 3 && strings.EqualFold(line[:3], "rem") &&
		(len(line) == 3 || strings.ContainsAny(line[3:4], " \t\r\n"))
}

// destination returns the span of the device name, preserving whitespace,
// descriptor numbers, quotes, and the order of redirections.
func destination(s string, i int) (int, int) {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	quoted := i < len(s) && s[i] == '"'
	if quoted {
		i++
	}
	if len(s)-i < 3 || !strings.EqualFold(s[i:i+3], "nul") {
		return 0, 0
	}
	end := i + 3
	if end < len(s) && s[end] == ':' {
		end++
	}
	boundary := end
	if quoted {
		if end == len(s) || s[end] != '"' {
			return 0, 0
		}
		boundary++
	}
	if boundary < len(s) && !strings.ContainsAny(s[boundary:boundary+1], " \t\r\n&|()<>") {
		return 0, 0
	}
	return i, end
}

// Rewrite accepts an ASCII or UTF-8 batch file or /C command body. Leave
// substitutions to cmd. Never insert unvalidated environment data into code.
func Rewrite(s, pipe string, spare int) (string, error) {
	if !ValidPipe(pipe) {
		return "", errors.New("invalid private null pipe")
	}
	if strings.IndexByte(s, 0) >= 0 || !utf8.ValidString(s) {
		return s, nil
	}
	var b strings.Builder
	last := 0
	for start := 0; start < len(s); {
		n := strings.IndexByte(s[start:], '\n')
		end := len(s)
		if n >= 0 {
			end = start + n + 1
		}
		line := s[start:end]
		if !comment(line) {
			quoted := false
			for i := 0; i < len(line); i++ {
				switch line[i] {
				case '"':
					quoted = !quoted
				case '^':
					if !quoted {
						i++
					}
				case '<', '>':
					if quoted {
						continue
					}
					a, z := destination(line, i+1)
					if z == 0 {
						continue
					}
					spare -= len(pipe) - (z - a)
					if spare < 0 {
						return "", errors.New("null redirection exceeds size limit")
					}
					b.WriteString(s[last : start+a])
					b.WriteString(pipe)
					last = start + z
					i = z - 1
					if line[a-1] == '"' {
						i++
					}
				}
			}
		}
		start = end
	}
	if last == 0 {
		return s, nil
	}
	b.WriteString(s[last:])
	return b.String(), nil
}

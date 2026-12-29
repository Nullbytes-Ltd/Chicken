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

// TYPE and COPY check their source as a disk file. Restrict this case
// to the first operand of a command, never ordinary arguments or echo text.
var fileSource = regexp.MustCompile(`(?i)^[ \t(]*@?(?:type|copy)[ \t]+`)
var driveRoot = regexp.MustCompile(`^[A-Za-z]:\\$`)

// Rewrite accepts an ASCII or UTF-8 batch file or /C command body. Leave
// substitutions to cmd. Never insert unvalidated environment data into code.
func Rewrite(s, pipe, sdk string, spare int) (string, error) {
	if !ValidPipe(pipe) || !driveRoot.MatchString(sdk) {
		return "", errors.New("invalid private stream paths")
	}
	if strings.IndexByte(s, 0) >= 0 || !utf8.ValidString(s) {
		return s, nil
	}
	empty := sdk + `shell\empty`
	var b strings.Builder
	last := 0
	for start := 0; start < len(s); {
		n := strings.IndexByte(s[start:], '\n')
		end := len(s)
		if n >= 0 {
			end = start + n + 1
		}
		line := s[start:end]
		start = end
		if comment(line) {
			continue
		}
		quoted, command := false, true
		size := len(strings.TrimRight(line, "\r\n"))
		for i := 0; i < len(line); i++ {
			target := pipe
			var a, z int
			if command {
				command = false
				if prefix := fileSource.FindString(line[i:]); prefix != "" {
					a, z = destination(line, i+len(prefix))
					target = empty
				}
			}
			if z == 0 {
				switch line[i] {
				case '"':
					quoted = !quoted
				case '^':
					if !quoted {
						i++
					}
				case '&', '|':
					command = !quoted
				case '<', '>':
					if !quoted {
						a, z = destination(line, i+1)
					}
				}
			}
			if z == 0 {
				continue
			}
			growth := len(target) - (z - a)
			spare -= growth
			size += growth
			if spare < 0 || size > 8191 {
				return "", errors.New("null redirection exceeds size limit")
			}
			offset := end - len(line)
			b.WriteString(s[last : offset+a])
			b.WriteString(target)
			last = offset + z
			i = z - 1
			if line[a-1] == '"' {
				i++
			}
		}
	}
	if last == 0 {
		return s, nil
	}
	b.WriteString(s[last:])
	return b.String(), nil
}

package winbatch

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Only inspect literal command positions. Leave shell expansion to cmd,
// including commands embedded in quoted data and escaped operators.
var script = regexp.MustCompile(`(?i)^[ \t(]*@?(?:call[ \t]+)?(?:"([^"\r\n]+\.(?:bat|cmd))"|([^" \t\r\n&|<>()]+\.(?:bat|cmd)))(?:[ \t\r\n&|<>()]|$)`)

// Scripts visits explicit .cmd/.bat names, preserving command arguments,
// quoting, separators and spelling of the parent path. A caller may replace
// only the basename with that of a private sibling copy.
func Scripts(s string, spare int, replace func(string) (string, error)) (string, error) {
	if strings.IndexByte(s, 0) >= 0 || !utf8.ValidString(s) {
		return s, nil
	}
	var b strings.Builder
	command, quoted := true, false
	last := 0
	for i := 0; i < len(s); i++ {
		if command {
			command = false
			if comment(s[i:]) {
				n := strings.IndexByte(s[i:], '\n')
				if n < 0 {
					break
				}
				i += n
			} else if m := script.FindStringSubmatchIndex(s[i:]); m != nil {
				a, z := m[2], m[3]
				if a < 0 {
					a, z = m[4], m[5]
				}
				path := s[i+a : i+z]
				name, err := replace(path)
				if err != nil {
					return "", err
				}
				if name != "" {
					base := strings.LastIndexAny(path, `\/`) + 1
					if base == 0 && len(path) >= 5 && strings.EqualFold(path[:5], "%~dp0") {
						base = 5
					}
					spare -= len(name) - (len(path) - base)
					if spare < 0 {
						return "", errors.New("expanded batch script too large")
					}
					b.WriteString(s[last : i+a+base])
					b.WriteString(name)
					last = i + z
				}
				i += z - 1
				if m[2] >= 0 {
					i++
				}
				continue
			}
		}
		switch s[i] {
		case '\n':
			command, quoted = true, false
		case '"':
			quoted = !quoted
		case '^':
			if !quoted {
				i++
			}
		case '&', '|':
			command = !quoted
		}
	}
	if last == 0 {
		return s, nil
	}
	b.WriteString(s[last:])
	result := b.String()
	for rest := result; rest != ""; {
		line, tail, _ := strings.Cut(rest, "\n")
		if len(strings.TrimSuffix(line, "\r")) > 8191 {
			return "", errors.New("expanded batch line too long")
		}
		rest = tail
	}
	return result, nil
}

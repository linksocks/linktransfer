package croc

import (
	"fmt"
	"regexp"
	"strings"
)

type ignorePattern struct {
	include  bool
	dirOnly  bool
	basename bool
	parts    []*regexp.Regexp
}

func parseIgnorePattern(line string) (ignorePattern, bool) {
	var p ignorePattern
	line = strings.TrimSuffix(line, "\r")
	for strings.HasSuffix(line, " ") {
		escaped := false
		for i := len(line) - 2; i >= 0 && line[i] == '\\'; i-- {
			escaped = !escaped
		}
		if escaped {
			break
		}
		line = line[:len(line)-1]
	}
	if line == "" || strings.HasPrefix(line, "#") {
		return p, false
	}
	p.include = strings.HasPrefix(line, "!")
	if p.include {
		line = line[1:]
	}
	p.dirOnly = strings.HasSuffix(line, "/")
	if p.dirOnly {
		line = strings.TrimSuffix(line, "/")
	}
	p.basename = !strings.Contains(line, "/")
	line = strings.TrimPrefix(line, "/")
	if line == "" {
		return p, false
	}
	line = strings.ReplaceAll(line, "\\/", "/")
	for _, component := range strings.Split(line, "/") {
		if component == "" {
			return p, false
		}
		if !p.basename && len(component) >= 2 && strings.Trim(component, "*") == "" {
			p.parts = append(p.parts, nil)
			continue
		}
		re, ok := compileIgnoreComponent(component)
		if !ok {
			return p, false
		}
		p.parts = append(p.parts, re)
	}
	return p, true
}

// Git wildmatch operates on bytes, including filenames containing invalid UTF-8.
// Map non-ASCII bytes to individual runes before matching with RE2.
func ignoreMatchText(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 128 {
			var b strings.Builder
			b.Grow(len(s))
			for j := 0; j < len(s); j++ {
				b.WriteRune(rune(s[j]))
			}
			return b.String()
		}
	}
	return s
}

func compileIgnoreComponent(pattern string) (*regexp.Regexp, bool) {
	var b strings.Builder
	b.WriteString("(?s)\\A")
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteByte('.')
		case '\\':
			i++
			if i == len(pattern) {
				return nil, false
			}
			fmt.Fprintf(&b, "\\x%02x", pattern[i])
		case '[':
			end, ok := writeIgnoreClass(&b, pattern, i+1)
			if !ok {
				return nil, false
			}
			i = end
		default:
			fmt.Fprintf(&b, "\\x%02x", pattern[i])
		}
	}
	b.WriteString("\\z")
	re, err := regexp.Compile(b.String())
	return re, err == nil
}

func writeIgnoreClass(b *strings.Builder, pattern string, start int) (int, bool) {
	b.WriteByte('[')
	i := start
	if i < len(pattern) && (pattern[i] == '!' || pattern[i] == '^') {
		b.WriteByte('^')
		i++
	}
	first := true
	for i < len(pattern) {
		ch := pattern[i]
		if ch == ']' && !first {
			b.WriteByte(']')
			return i, true
		}
		if strings.HasPrefix(pattern[i:], "[:") {
			end := strings.Index(pattern[i+2:], ":]")
			if end < 0 {
				return 0, false
			}
			end += i + 2
			name := pattern[i+2 : end]
			switch name {
			case "alnum", "alpha", "blank", "cntrl", "digit", "graph", "lower", "print", "punct", "space", "upper", "xdigit":
				b.WriteString(pattern[i : end+2])
			default:
				return 0, false
			}
			i = end + 2
		} else if ch == '\\' {
			i++
			if i == len(pattern) {
				return 0, false
			}
			fmt.Fprintf(b, "\\x%02x", pattern[i])
			i++
		} else {
			if ch == '-' && !first && i+1 < len(pattern) && pattern[i+1] != ']' {
				b.WriteByte('-')
			} else {
				fmt.Fprintf(b, "\\x%02x", ch)
			}
			i++
		}
		first = false
	}
	return 0, false
}

func (p ignorePattern) matches(path []string, isDir bool) bool {
	if len(path) == 0 || (p.dirOnly && !isDir) {
		return false
	}
	if p.basename {
		return p.parts[0].MatchString(ignoreMatchText(path[len(path)-1]))
	}
	// A trailing /** matches descendants only. An interior /**/ also matches zero directories.
	matched := make([]bool, len(path)+1)
	matched[0] = true
	for i, part := range p.parts {
		next := make([]bool, len(path)+1)
		if part == nil {
			if i == len(p.parts)-1 {
				for j := 1; j <= len(path); j++ {
					next[j] = matched[j-1] || next[j-1]
				}
			} else {
				next[0] = matched[0]
				for j := 1; j <= len(path); j++ {
					next[j] = matched[j] || next[j-1]
				}
			}
		} else {
			for j, component := range path {
				next[j+1] = matched[j] && part.MatchString(ignoreMatchText(component))
			}
		}
		matched = next
	}
	return matched[len(path)]
}

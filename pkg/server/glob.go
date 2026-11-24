package server

import (
	"fmt"
	"regexp"
	"strings"
)

// compileGlob turns a pattern into a matcher for slash-separated names.
//
//   - matches any run of characters within one segment
//     **  matches any run of characters, including slashes
//     ?   matches one character other than a slash
//
// A pattern ending in "/" matches everything beneath that directory, and
// "**/" also matches zero directories, so "**/*.go" matches "main.go".
func compileGlob(pattern string) (*regexp.Regexp, error) {
	if pattern == "" {
		return nil, fmt.Errorf("empty pattern")
	}
	if strings.HasSuffix(pattern, "/") {
		pattern += "**"
	}
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case c == '*' && strings.HasPrefix(pattern[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case c == '*' && strings.HasPrefix(pattern[i:], "**"):
			b.WriteString(".*")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// matchAny reports whether name matches at least one pattern. No patterns
// means no restriction, which matches. Patterns that fail to compile were
// rejected when the rule was saved and are skipped here.
func matchAny(patterns []string, name string) bool {
	if len(patterns) == 0 {
		return true
	}
	for _, p := range patterns {
		if re, err := compileGlob(p); err == nil && re.MatchString(name) {
			return true
		}
	}
	return false
}

// Package version holds the build version, set with -ldflags, and says how
// versions compare.
package version

import (
	"regexp"
	"strconv"
)

// Version is overridden at build time.
var Version = "dev"

// releaseRE is the release numbers at the start of a version: "v0.0.16",
// also in "v0.0.16-3-gabc1234-dirty". The digits are bounded so that a
// version a runner reports cannot overflow.
var releaseRE = regexp.MustCompile(`^v?(\d{1,9})\.(\d{1,9})\.(\d{1,9})`)

// Release reads the release numbers of a version. ok is false for a version
// that is not a release, such as "dev".
func Release(v string) (parts [3]int, ok bool) {
	m := releaseRE.FindStringSubmatch(v)
	if m == nil {
		return parts, false
	}
	for i := range parts {
		parts[i], _ = strconv.Atoi(m[i+1])
	}
	return parts, true
}

// Older reports whether a is a release older than b. Only the release
// numbers count: a build a few commits past a tag, or with local changes, is
// as new as that tag. It is false when either is not a release.
func Older(a, b string) bool {
	x, okA := Release(a)
	y, okB := Release(b)
	if !okA || !okB {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] < y[i]
		}
	}
	return false
}

// AtLeast reports whether v is the release want or a later one. A version
// that is not a release, such as a development build, counts as new.
func AtLeast(v string, want [3]int) bool {
	parts, ok := Release(v)
	if !ok {
		return true
	}
	for i := range parts {
		if parts[i] != want[i] {
			return parts[i] > want[i]
		}
	}
	return true
}

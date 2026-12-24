package core

import (
	"slices"
	"strconv"
	"strings"
)

// PresentNames is the first version with the present names (DESIGN §10, Former
// names). It is also the first one that remembers when it wrote its mirror.
const PresentNames = "1.4"

// VersionBefore reports whether version is a dotted number below limit.
func VersionBefore(version, limit string) bool {
	v, ok := DottedVersion(version)
	l, okl := DottedVersion(limit)
	return ok && okl && slices.Compare(v, l) < 0
}

// DottedVersion splits a version such as 1.4.0 into its numbers, without zeros at
// the end.
func DottedVersion(v string) ([]int, bool) {
	var out []int
	for _, part := range strings.Split(v, ".") {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || part[0] == '+' || part[0] == '-' {
			return nil, false
		}
		out = append(out, n)
	}
	for len(out) > 0 && out[len(out)-1] == 0 {
		out = out[:len(out)-1]
	}
	return out, true
}

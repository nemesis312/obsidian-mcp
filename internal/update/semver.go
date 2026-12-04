package update

import (
	"errors"
	"regexp"
	"strings"
)

// maxVersionLen bounds every version string the package looks at.
const maxVersionLen = 128

// describeRE is the output of `git describe --tags --always --dirty` when it
// is a tag plus commits: <tag>-<n>-g<hash>[-dirty].
var describeRE = regexp.MustCompile(`^(.+)-([0-9]+)-g([0-9a-f]{4,40})(-dirty)?$`)

// semver is a parsed Semantic Versioning 2.0.0 version. Numbers are kept as
// decimal strings so a huge number cannot overflow.
type semver struct {
	major, minor, patch string
	pre                 []string
}

// Canonical returns v as a "v"-prefixed semantic version and true. A git
// describe string becomes the base version with build metadata ("v2.0.0-3-gabc1234-dirty"
// is "v2.0.0+3.gabc1234.dirty"), and "v2.0.0-dirty" (a tag with local edits)
// is "v2.0.0+dirty", so both compare equal to their base. Anything
// that is not a semantic version comes back trimmed and unchanged with false.
func Canonical(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > maxVersionLen {
		return v, false
	}
	if m := describeRE.FindStringSubmatch(v); m != nil {
		if _, err := parse(m[1]); err == nil && !strings.Contains(m[1], "+") {
			meta := m[2] + ".g" + m[3]
			if m[4] != "" {
				meta += ".dirty"
			}
			return withV(m[1]) + "+" + meta, true
		}
	}
	if base, ok := strings.CutSuffix(v, "-dirty"); ok && !strings.Contains(base, "+") {
		if _, err := parse(base); err == nil {
			return withV(base) + "+dirty", true
		}
	}
	if _, err := parse(v); err != nil {
		return v, false
	}
	return withV(v), true
}

func withV(v string) string {
	if strings.HasPrefix(v, "v") {
		return v
	}
	return "v" + v
}

var errBadVersion = errors.New("not a semantic version")

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '-') {
			return false
		}
	}
	return true
}

// noLeadingZero reports whether a numeric string is "0" or has no leading 0.
func noLeadingZero(s string) bool { return s == "0" || s[0] != '0' }

// parse reads a semantic version with an optional "v". Build metadata is
// validated and dropped. It never allocates more than the input is long.
func parse(v string) (semver, error) {
	var out semver
	if len(v) > maxVersionLen {
		return out, errBadVersion
	}
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexByte(v, '+'); i >= 0 {
		for _, id := range strings.Split(v[i+1:], ".") {
			if !isIdent(id) {
				return out, errBadVersion
			}
		}
		v = v[:i]
	}
	core := v
	if i := strings.IndexByte(v, '-'); i >= 0 {
		core = v[:i]
		for _, id := range strings.Split(v[i+1:], ".") {
			if !isIdent(id) || (isDigits(id) && !noLeadingZero(id)) {
				return out, errBadVersion
			}
			out.pre = append(out.pre, id)
		}
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return out, errBadVersion
	}
	for _, p := range parts {
		if !isDigits(p) || !noLeadingZero(p) {
			return out, errBadVersion
		}
	}
	out.major, out.minor, out.patch = parts[0], parts[1], parts[2]
	return out, nil
}

// cmpNum compares two decimal strings without leading zeros.
func cmpNum(a, b string) int {
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

// Compare orders two versions by SemVer 2.0.0 precedence: -1 when a is older
// than b, 0 when equal, 1 when newer. Build metadata is ignored, a leading "v"
// is optional, and git describe strings count as their base version. A string
// that is not a semantic version is an error.
func Compare(a, b string) (int, error) {
	pa, err := parseCanonical(a)
	if err != nil {
		return 0, err
	}
	pb, err := parseCanonical(b)
	if err != nil {
		return 0, err
	}
	for _, c := range [3]int{cmpNum(pa.major, pb.major), cmpNum(pa.minor, pb.minor), cmpNum(pa.patch, pb.patch)} {
		if c != 0 {
			return c, nil
		}
	}
	switch {
	case len(pa.pre) == 0 && len(pb.pre) == 0:
		return 0, nil
	case len(pa.pre) == 0:
		return 1, nil
	case len(pb.pre) == 0:
		return -1, nil
	}
	for i := 0; i < len(pa.pre) && i < len(pb.pre); i++ {
		if c := cmpIdent(pa.pre[i], pb.pre[i]); c != 0 {
			return c, nil
		}
	}
	switch {
	case len(pa.pre) < len(pb.pre):
		return -1, nil
	case len(pa.pre) > len(pb.pre):
		return 1, nil
	}
	return 0, nil
}

func parseCanonical(v string) (semver, error) {
	c, ok := Canonical(v)
	if !ok {
		return semver{}, errBadVersion
	}
	return parse(c)
}

// cmpIdent compares two prerelease identifiers: numeric ones numerically and
// below alphanumeric ones, alphanumeric ones in ASCII order.
func cmpIdent(a, b string) int {
	an, bn := isDigits(a), isDigits(b)
	switch {
	case an && bn:
		return cmpNum(a, b)
	case an:
		return -1
	case bn:
		return 1
	}
	return strings.Compare(a, b)
}

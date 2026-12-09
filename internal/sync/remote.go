package sync

import (
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// ValidRemote recognizes an intentionally narrow set of absolute Git URLs.
// Parse and validate only. Never echo the input or the parser error: either
// can include credentials the operator mistakenly put in the URL.
func ValidRemote(raw string) bool {
	if len(raw) > 2048 || strings.ContainsAny(raw, "?#%") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.HasPrefix(raw, u.Scheme+"://") || !validSyncHost(u) {
		return false
	}
	switch u.Scheme {
	case "https":
		if u.User != nil {
			return false
		}
	case "ssh":
		if u.User != nil {
			if _, password := u.User.Password(); password || !validSyncAtom(u.User.Username()) || strings.HasPrefix(u.User.Username(), "-") {
				return false
			}
		}
	default:
		return false
	}
	for _, part := range strings.Split(strings.TrimPrefix(u.Path, "/"), "/") {
		if !validSyncAtom(part) || part == "." || part == ".." {
			return false
		}
	}
	return u.Path != ""
}

// Host syntax permits DNS/IPv4 names or bracketed IPv6 addresses.
func validSyncHost(u *url.URL) bool {
	host := u.Hostname()
	authority := host
	if strings.Contains(host, ":") {
		addr, err := netip.ParseAddr(host)
		if err != nil || !addr.Is6() {
			return false
		}
		authority = "[" + host + "]"
	} else if !validSyncDNSName(host) {
		return false
	}

	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
		authority += ":" + port
	}
	return u.Host == authority
}

func validSyncDNSName(host string) bool {
	host = strings.TrimSuffix(host, ".") // a fully qualified DNS name
	for _, label := range strings.Split(host, ".") {
		if len(label) > 63 || !validSyncAtom(label) || strings.ContainsRune(label, '_') ||
			strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
	}
	return len(host) <= 253
}

// Git's branch syntax, narrowed to portable ASCII letters, digits and
// ._- within each slash-separated component. No refspecs or special HEAD.
func ValidBranch(branch string) bool {
	if len(branch) > 255 || strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "refs/") ||
		branch == "HEAD" || strings.Contains(branch, "..") || strings.HasSuffix(branch, ".") {
		return false
	}
	for _, part := range strings.Split(branch, "/") {
		if !validSyncAtom(part) || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

func validSyncAtom(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._-", c)) {
			return false
		}
	}
	return true
}

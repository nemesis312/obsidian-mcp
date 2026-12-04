// Package update resolves the running build's version and, only when asked,
// checks GitHub for a newer release. It is the only package of the module that
// imports net/http, and it never updates anything.
package update

import (
	"runtime"
	"runtime/debug"
	"strings"
)

// Info describes the running build.
type Info struct {
	Version   string // canonical ("v2.0.0") or "dev"
	Commit    string
	Date      string
	GoVersion string
	Source    string // "ldflags", "buildinfo" or "none"
}

// Resolve picks the version of the running build. A version set at link time
// (anything but "dev") wins. Otherwise the module version recorded by
// `go install` (debug.ReadBuildInfo, through read) is used, with the commit and
// time from its vcs settings. Otherwise the version is "dev". read may be nil.
func Resolve(ldVersion, ldCommit, ldDate string, read func() (*debug.BuildInfo, bool)) Info {
	info := Info{Version: "dev", Commit: ldCommit, Date: ldDate, GoVersion: runtime.Version(), Source: "none"}
	if v := strings.TrimSpace(ldVersion); v != "" && v != "dev" {
		c, _ := Canonical(v)
		info.Version, info.Source = bound(c), "ldflags"
		return info
	}
	if read == nil {
		return info
	}
	bi, ok := read()
	if !ok || bi == nil {
		return info
	}
	mv := strings.TrimSpace(bi.Main.Version)
	if mv == "" || mv == "(devel)" {
		return info
	}
	c, _ := Canonical(mv)
	info.Version, info.Source = bound(c), "buildinfo"
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			info.Commit = s.Value
			if len(info.Commit) > 12 {
				info.Commit = info.Commit[:12]
			}
		case "vcs.time":
			info.Date = s.Value
		}
	}
	return info
}

func bound(s string) string {
	if len(s) > maxVersionLen {
		return s[:maxVersionLen]
	}
	return s
}

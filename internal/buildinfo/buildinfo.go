// Package buildinfo reports the version of an Atlas binary.
//
// Version, Commit and Date are set at build time, for example:
//
//	go build -ldflags "-X github.com/rizkyagungnurbaskoro/atlas/internal/buildinfo.Version=v0.1.0" ./cmd/atlas
//
// scripts/build.sh sets all three. Without ldflags, Commit and Date fall
// back to the VCS stamp Go embeds (vcs.revision, vcs.time) when present.
package buildinfo

import (
	"runtime"
	"runtime/debug"
)

// Build-time values. They are variables, not constants, so that the
// linker's -X flag can set them.
var (
	Version = "dev"
	Commit  = "unknown"
	Date    = "unknown"
)

const (
	defaultVersion = "dev"
	unknown        = "unknown"
	// invalid replaces a value that is not printable ASCII or too long.
	invalid = "invalid"
	// maxValueLen bounds each printed value. It fits a SHA-256 commit
	// ID (64 characters) plus "-dirty"; versions and RFC 3339 dates are
	// far shorter.
	maxValueLen = 80
)

// String returns a one-line description such as
// "atlas v0.1.0 (commit 2ca9af6..., built 2026-11-21T10:00:00Z, go1.27.4 linux/amd64)".
func String() string {
	return format(resolve(Version, Commit, Date, debug.ReadBuildInfo),
		runtime.Version(), runtime.GOOS+"/"+runtime.GOARCH)
}

// info holds sanitized build values.
type info struct {
	version, commit, date string
}

// resolve applies the VCS fallback, then sanitizes every value. read is
// debug.ReadBuildInfo outside tests.
func resolve(version, commit, date string, read func() (*debug.BuildInfo, bool)) info {
	if commit == "" || commit == unknown || date == "" || date == unknown {
		if bi, ok := read(); ok && bi != nil {
			var revision, modified, vcsTime string
			for _, s := range bi.Settings {
				switch s.Key {
				case "vcs.revision":
					revision = s.Value
				case "vcs.modified":
					modified = s.Value
				case "vcs.time":
					vcsTime = s.Value
				}
			}
			if (commit == "" || commit == unknown) && revision != "" {
				commit = revision
				if modified == "true" {
					commit += "-dirty"
				}
			}
			if (date == "" || date == unknown) && vcsTime != "" {
				date = vcsTime
			}
		}
	}

	return info{
		version: sanitize(version, defaultVersion),
		commit:  sanitize(commit, unknown),
		date:    sanitize(date, unknown),
	}
}

func format(i info, goVersion, platform string) string {
	return "atlas " + i.version +
		" (commit " + i.commit +
		", built " + i.date +
		", " + sanitize(goVersion, unknown) +
		" " + sanitize(platform, unknown) + ")"
}

// sanitize returns fallback for an empty value and "invalid" for a value
// longer than maxValueLen or containing anything but printable ASCII
// (0x21-0x7E). Build-time inputs are never printed unchecked, so a bad
// ldflag cannot inject control characters or line breaks into output or
// logs.
func sanitize(s, fallback string) string {
	if s == "" {
		return fallback
	}
	if len(s) > maxValueLen {
		return invalid
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return invalid
		}
	}
	return s
}

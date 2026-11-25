package buildinfo

import (
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

func noBuildInfo() (*debug.BuildInfo, bool) { return nil, false }

func vcsBuildInfo(settings ...string) func() (*debug.BuildInfo, bool) {
	return func() (*debug.BuildInfo, bool) {
		bi := &debug.BuildInfo{}
		for i := 0; i+1 < len(settings); i += 2 {
			bi.Settings = append(bi.Settings, debug.BuildSetting{Key: settings[i], Value: settings[i+1]})
		}
		return bi, true
	}
}

func TestResolve(t *testing.T) {
	const rev = "2ca9af6e0c9d4f2b8a1e3c5d7f9b0a2c4e6f8a1b"

	tests := []struct {
		name                  string
		version, commit, date string
		read                  func() (*debug.BuildInfo, bool)
		want                  info
	}{
		{
			name:    "defaults without build info",
			version: "dev", commit: "unknown", date: "unknown",
			read: noBuildInfo,
			want: info{"dev", "unknown", "unknown"},
		},
		{
			name:    "ldflags win over vcs stamp",
			version: "v0.1.0", commit: "abc123", date: "2026-11-21T10:00:00Z",
			read: vcsBuildInfo("vcs.revision", rev, "vcs.time", "2020-01-01T00:00:00Z"),
			want: info{"v0.1.0", "abc123", "2026-11-21T10:00:00Z"},
		},
		{
			name:    "vcs fallback when ldflags absent",
			version: "dev", commit: "unknown", date: "unknown",
			read: vcsBuildInfo("vcs.revision", rev, "vcs.time", "2026-11-20T09:00:00Z", "vcs.modified", "false"),
			want: info{"dev", rev, "2026-11-20T09:00:00Z"},
		},
		{
			name:    "vcs fallback marks modified tree dirty",
			version: "dev", commit: "unknown", date: "unknown",
			read: vcsBuildInfo("vcs.revision", rev, "vcs.modified", "true"),
			want: info{"dev", rev + "-dirty", "unknown"},
		},
		{
			name:    "build info without vcs keeps unknown",
			version: "dev", commit: "unknown", date: "unknown",
			read: vcsBuildInfo("-trimpath", "true"),
			want: info{"dev", "unknown", "unknown"},
		},
		{
			name:    "empty ldflags fall back to defaults",
			version: "", commit: "", date: "",
			read: noBuildInfo,
			want: info{"dev", "unknown", "unknown"},
		},
		{
			name:    "only missing date uses vcs time",
			version: "v1", commit: "abc", date: "unknown",
			read: vcsBuildInfo("vcs.revision", rev, "vcs.time", "2026-11-20T09:00:00Z"),
			want: info{"v1", "abc", "2026-11-20T09:00:00Z"},
		},
		{
			name:    "control characters are rejected",
			version: "v1\n[fake] log line", commit: "abc\x1b[31m", date: "2026\t11",
			read: noBuildInfo,
			want: info{"invalid", "invalid", "invalid"},
		},
		{
			name:    "spaces and non-ascii are rejected",
			version: "v1 beta", commit: "abcé", date: "unknown",
			read: noBuildInfo,
			want: info{"invalid", "invalid", "unknown"},
		},
		{
			name:    "overlong value is rejected",
			version: strings.Repeat("v", maxValueLen+1), commit: strings.Repeat("a", maxValueLen), date: "unknown",
			read: noBuildInfo,
			want: info{"invalid", strings.Repeat("a", maxValueLen), "unknown"},
		},
		{
			name:    "hostile vcs value is rejected",
			version: "dev", commit: "unknown", date: "unknown",
			read: vcsBuildInfo("vcs.revision", "abc\r\ndef"),
			want: info{"dev", "invalid", "unknown"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolve(tt.version, tt.commit, tt.date, tt.read)
			if got != tt.want {
				t.Fatalf("resolve() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestFormat(t *testing.T) {
	got := format(info{"v0.1.0", "abc123", "2026-11-21T10:00:00Z"}, "go1.27.4", "linux/amd64")
	want := "atlas v0.1.0 (commit abc123, built 2026-11-21T10:00:00Z, go1.27.4 linux/amd64)"
	if got != want {
		t.Fatalf("format() = %q, want %q", got, want)
	}
}

func TestStringDescribesThisBinary(t *testing.T) {
	got := String()

	if !strings.HasPrefix(got, "atlas ") {
		t.Fatalf("String() = %q, want prefix %q", got, "atlas ")
	}
	if strings.ContainsAny(got, "\r\n") {
		t.Fatalf("String() = %q, want a single line", got)
	}
	platform := " " + runtime.GOOS + "/" + runtime.GOARCH + ")"
	if !strings.HasSuffix(got, platform) {
		t.Fatalf("String() = %q, want suffix %q", got, platform)
	}
	if !strings.Contains(got, "(commit ") || !strings.Contains(got, ", built ") {
		t.Fatalf("String() = %q, want commit and build date fields", got)
	}
}

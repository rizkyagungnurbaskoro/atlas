package main

import (
	"bytes"
	"testing"

	"github.com/rizkyagungnurbaskoro/atlas/internal/buildinfo"
)

func TestHandleVersionFlag(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{name: "--version", args: []string{"--version"}, want: true},
		{name: "-version", args: []string{"-version"}, want: true},
		{name: "--version with trailing args", args: []string{"--version", "x"}, want: true},
		{name: "no args starts the controller", args: nil},
		{name: "unknown flag keeps being ignored", args: []string{"--verbose"}},
		{name: "bare word is not a flag", args: []string{"version"}},
		{name: "version not first", args: []string{"x", "--version"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			got := handleVersionFlag(tt.args, &out)
			if got != tt.want {
				t.Fatalf("handleVersionFlag(%q) = %t, want %t", tt.args, got, tt.want)
			}

			want := ""
			if tt.want {
				want = buildinfo.String() + "\n"
			}
			if out.String() != want {
				t.Fatalf("output = %q, want %q", out.String(), want)
			}
		})
	}
}

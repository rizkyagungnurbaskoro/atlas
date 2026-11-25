package main

import (
	"bytes"
	"testing"

	"github.com/rizkyagungnurbaskoro/atlas/internal/buildinfo"
)

func TestIsVersionCommand(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{name: "version", args: []string{"version"}, want: true},
		{name: "--version", args: []string{"--version"}, want: true},
		{name: "no args", args: nil},
		{name: "single dash", args: []string{"-version"}},
		{name: "uppercase", args: []string{"VERSION"}},
		{name: "extra argument", args: []string{"version", "extra"}},
		{name: "apps subcommand", args: []string{"apps", "version"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isVersionCommand(tt.args); got != tt.want {
				t.Fatalf("isVersionCommand(%q) = %t, want %t", tt.args, got, tt.want)
			}
		})
	}
}

func TestPrintVersionDoesNotNeedController(t *testing.T) {
	// An invalid controller URL and token would fail any command that
	// talks to the Controller; version must not read them.
	t.Setenv("ATLAS_CONTROLLER_URL", "http://example.com:9000/not-allowed")
	t.Setenv("ATLAS_API_TOKEN", "short")

	var out bytes.Buffer
	if err := printVersion(&out); err != nil {
		t.Fatalf("printVersion() error = %v", err)
	}

	if want := buildinfo.String() + "\n"; out.String() != want {
		t.Fatalf("printVersion() wrote %q, want %q", out.String(), want)
	}
}

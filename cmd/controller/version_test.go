package main

import (
	"bytes"
	"errors"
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
			got, err := handleVersionFlag(tt.args, &out)
			if err != nil {
				t.Fatalf("handleVersionFlag(%q) error = %v", tt.args, err)
			}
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

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("stdout closed") }

func TestHandleVersionFlagReportsWriteError(t *testing.T) {
	handled, err := handleVersionFlag([]string{"--version"}, failingWriter{})
	if !handled {
		t.Fatal("handleVersionFlag() handled = false, want true")
	}
	if err == nil {
		t.Fatal("handleVersionFlag() error = nil, want the write error")
	}
}

func TestHandleVersionFlagIgnoresWriterWhenNotRequested(t *testing.T) {
	handled, err := handleVersionFlag([]string{"--verbose"}, failingWriter{})
	if handled || err != nil {
		t.Fatalf("handleVersionFlag() = %t, %v; want false, nil", handled, err)
	}
}

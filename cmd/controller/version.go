package main

import (
	"fmt"
	"io"

	"github.com/rizkyagungnurbaskoro/atlas/internal/buildinfo"
)

// handleVersionFlag reports whether the first argument (os.Args[1:]) is
// --version or -version and, if so, prints the build description to w
// and returns any write error. Other arguments are ignored, as they
// always have been.
func handleVersionFlag(args []string, w io.Writer) (bool, error) {
	if len(args) == 0 || (args[0] != "--version" && args[0] != "-version") {
		return false, nil
	}
	_, err := fmt.Fprintln(w, buildinfo.String())
	return true, err
}

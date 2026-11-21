package main

import (
	"fmt"
	"io"

	"github.com/rizkyagungnurbaskoro/atlas/internal/buildinfo"
)

// handleVersionFlag prints the build description to w and reports true
// when the first argument (os.Args[1:]) is --version or -version. Other
// arguments are ignored, as they always have been.
func handleVersionFlag(args []string, w io.Writer) bool {
	if len(args) == 0 || (args[0] != "--version" && args[0] != "-version") {
		return false
	}
	fmt.Fprintln(w, buildinfo.String())
	return true
}

package main

import (
	"fmt"
	"io"

	"github.com/rizkyagungnurbaskoro/atlas/internal/buildinfo"
)

// isVersionCommand reports whether args (os.Args[1:]) ask for the
// version: exactly "version" or "--version".
func isVersionCommand(args []string) bool {
	return len(args) == 1 && (args[0] == "version" || args[0] == "--version")
}

// printVersion writes the build description. It reads no configuration
// and never contacts the Controller.
func printVersion(w io.Writer) error {
	_, err := fmt.Fprintln(w, buildinfo.String())
	return err
}

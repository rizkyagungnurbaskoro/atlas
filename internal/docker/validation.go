package docker

import (
	"fmt"
	"regexp"
	"strings"
)

var appNamePattern = regexp.MustCompile(
	`^[a-z][a-z0-9-]{0,39}$`,
)

// Environment variable names must start with a letter
// or underscore and contain only letters, numbers, or underscores.
var envNamePattern = regexp.MustCompile(
	`^[A-Za-z_][A-Za-z0-9_]*$`,
)

// Validate checks whether the deployment specification is safe.
func (s DeploySpec) Validate() error {
	// Validate application name.
	if !appNamePattern.MatchString(s.Name) {
		return fmt.Errorf(
			"invalid application name: use 1-40 lowercase letters, numbers, or hyphens; start with a letter",
		)
	}

	// Validate Docker image.
	if strings.TrimSpace(s.Image) == "" {
		return fmt.Errorf("Docker image cannot be empty")
	}

	if strings.TrimSpace(s.Image) != s.Image ||
		strings.ContainsAny(s.Image, " \t\n\r") {
		return fmt.Errorf("Docker image contains invalid whitespace")
	}

	// Validate ports.
	if s.HostPort == 0 {
		return fmt.Errorf("host port must be between 1 and 65535")
	}

	if s.ContainerPort == 0 {
		return fmt.Errorf("container port must be between 1 and 65535")
	}

	// Validate memory limit in MiB.
	if s.MemoryMB < 64 || s.MemoryMB > 4096 {
		return fmt.Errorf("memory must be between 64 and 4096 MiB")
	}

	// Validate CPU allocation.
	if !(s.CPUs >= 0.1 && s.CPUs <= 4.0) {
		return fmt.Errorf("CPUs must be between 0.1 and 4.0")
	}

	// Validate environment variables.
	for key, value := range s.Env {
		// Validate environment variable names.
		if !envNamePattern.MatchString(key) {
			return fmt.Errorf(
				"invalid environment variable name: %q",
				key,
			)
		}

		// Environment variable values must not contain null bytes.
		if strings.ContainsRune(value, '\x00') {
			return fmt.Errorf(
				"environment variable %q contains a null byte",
				key,
			)
		}
	}

	return nil
}

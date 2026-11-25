package docker

import (
	"fmt"
	"path"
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

// Atlas volume names use lowercase letters, numbers,
// underscores, periods, and hyphens.
var volumeNamePattern = regexp.MustCompile(
	`^[a-z0-9][a-z0-9_.-]{0,63}$`,
)

// readinessPathPattern allows an origin-form request target made of
// RFC 3986 path and query characters. It excludes spaces, CR, LF, '#'
// and every other byte that could alter the probe request line.
var readinessPathPattern = regexp.MustCompile(
	`^/[A-Za-z0-9._~!$&'()*+,;=:@%/?-]*$`,
)

const (
	maxReadinessPathLength     = 256
	maxReadinessTimeoutSeconds = 120
)

// validReadinessPath reports whether p may be sent as the readiness
// probe request target.
func validReadinessPath(p string) bool {
	return len(p) <= maxReadinessPathLength && readinessPathPattern.MatchString(p)
}

// Validate checks the readiness settings. Errors never echo the values.
func (r ReadinessSpec) Validate() error {
	if r.Path != "" && !validReadinessPath(r.Path) {
		return fmt.Errorf(
			"invalid readiness path: must start with / and use at most %d URL path or query characters (no spaces, control characters, or #)",
			maxReadinessPathLength,
		)
	}

	if r.TimeoutSeconds < 0 || r.TimeoutSeconds > maxReadinessTimeoutSeconds {
		return fmt.Errorf(
			"readiness timeout must be between 1 and %d seconds (0 selects the default)",
			maxReadinessTimeoutSeconds,
		)
	}

	return nil
}

// Validate checks whether the deployment specification is safe.
func (s DeploySpec) Validate() error {
	// Validate application name.
	if !appNamePattern.MatchString(s.Name) {
		return fmt.Errorf(
			"invalid application name: use 1-40 lowercase letters, numbers, or hyphens; start with a letter",
		)
	}

	// The names of Atlas's own proxy container and network are reserved.
	// Only these two exact names: other atlas- names stay valid.
	if s.Name == atlasProxyContainer || s.Name == atlasNetworkName {
		return fmt.Errorf("invalid application name: %s is reserved by Atlas", s.Name)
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

	// Validate named volume configurations.
	seenPaths := make(map[string]bool)

	for _, volume := range s.Volumes {

		// Validate volume name.
		if !volumeNamePattern.MatchString(volume.Name) {
			return fmt.Errorf(
				"invalid volume name: %q",
				volume.Name,
			)
		}

		// Container paths must be absolute Linux paths.
		if !path.IsAbs(volume.ContainerPath) {
			return fmt.Errorf(
				"volume %q requires an absolute container path",
				volume.Name,
			)
		}

		// Reject root mounts, non-canonical paths,
		// and characters that complicate mount handling.
		if volume.ContainerPath == "/" ||
			path.Clean(volume.ContainerPath) != volume.ContainerPath ||
			strings.ContainsAny(volume.ContainerPath, " \t\r\n\\:\x00") {
			return fmt.Errorf(
				"invalid container path for volume %q",
				volume.Name,
			)
		}

		// Prevent mounts over sensitive system directories.
		for _, reserved := range []string{
			"/proc",
			"/sys",
			"/dev",
			"/run",
			"/var/run",
		} {
			if volume.ContainerPath == reserved ||
				strings.HasPrefix(
					volume.ContainerPath,
					reserved+"/",
				) {
				return fmt.Errorf(
					"volume %q cannot mount to reserved path %q",
					volume.Name,
					volume.ContainerPath,
				)
			}
		}

		// Prevent duplicate mount destinations.
		if seenPaths[volume.ContainerPath] {
			return fmt.Errorf(
				"duplicate volume container path: %q",
				volume.ContainerPath,
			)
		}

		seenPaths[volume.ContainerPath] = true
	}

	// Validate the optional readiness check.
	if s.Readiness != nil {
		if err := s.Readiness.Validate(); err != nil {
			return err
		}
	}

	return nil
}

package docker

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// resolveDockerHost determines the Docker Engine endpoint.
//
// An explicit DOCKER_CONTEXT takes precedence over DOCKER_HOST,
// matching Docker CLI configuration precedence.
//
// Without either override, the active Docker CLI context is used.
func resolveDockerHost() (string, error) {
	contextName := strings.TrimSpace(os.Getenv("DOCKER_CONTEXT"))

	if contextName == "" {
		if host := strings.TrimSpace(os.Getenv("DOCKER_HOST")); host != "" {
			return host, nil
		}

		output, err := exec.Command(
			"docker", "context", "show",
		).Output()
		if err != nil {
			return "", fmt.Errorf(
				"determine active Docker context: %w", err,
			)
		}

		contextName = strings.TrimSpace(string(output))
	}

	if contextName == "" {
		return "", fmt.Errorf("Docker context name is empty")
	}

	output, err := exec.Command(
		"docker",
		"context",
		"inspect",
		contextName,
		"--format",
		"{{.Endpoints.docker.Host}}",
	).Output()
	if err != nil {
		return "", fmt.Errorf(
			"inspect Docker context %q: %w",
			contextName,
			err,
		)
	}

	host := strings.TrimSpace(string(output))
	if host == "" {
		return "", fmt.Errorf(
			"Docker context %q has no Docker endpoint",
			contextName,
		)
	}

	// Initial implementation supports local Unix sockets only.
	// Remote SSH and TLS contexts will be handled separately.
	if !strings.HasPrefix(host, "unix://") {
		return "", fmt.Errorf(
			"Docker context %q uses unsupported endpoint %q",
			contextName,
			host,
		)
	}

	return host, nil
}

package docker

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// resolveDockerHost determines the Docker Engine endpoint.
//
// An explicit DOCKER_CONTEXT takes precedence over DOCKER_HOST,
// matching Docker CLI configuration precedence. Like Docker contexts,
// DOCKER_HOST must use a unix:// socket URL; other schemes are refused
// with an error that does not echo the configured value.
//
// Without either override, the active Docker CLI context is used.
func resolveDockerHost() (string, error) {
	contextName := strings.TrimSpace(os.Getenv("DOCKER_CONTEXT"))

	if contextName == "" {
		if host := strings.TrimSpace(os.Getenv("DOCKER_HOST")); host != "" {
			socketPath, ok := strings.CutPrefix(host, "unix://")
			if !ok || socketPath == "" {
				return "", errors.New(
					"unsupported DOCKER_HOST: must be a unix:// socket path " +
						"(for example unix:///var/run/docker.sock); " +
						"other schemes (tcp, ssh, http, npipe) are not supported",
				)
			}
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

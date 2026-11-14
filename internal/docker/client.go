package docker

import (
	"fmt"

	"github.com/moby/moby/client"
)

// NewClient creates a Docker SDK client using the resolved
// Docker endpoint and environment-based configuration.
func NewClient() (*client.Client, error) {
	host, err := resolveDockerHost()
	if err != nil {
		return nil, fmt.Errorf("resolve Docker host: %w", err)
	}

	cli, err := client.New(
		client.FromEnv,
		client.WithHost(host),
	)
	if err != nil {
		return nil, fmt.Errorf("create Docker client: %w", err)
	}

	return cli, nil
}

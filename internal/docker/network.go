package docker

import (
	"context"
	"fmt"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

const atlasNetworkName = "atlas-network"

// ensureAtlasNetwork ensures the shared Atlas Docker
// bridge network exists.
func (m *Manager) ensureAtlasNetwork(ctx context.Context) error {

	// Step 1: Check whether the network exists.
	result, err := m.client.NetworkInspect(
		ctx,
		atlasNetworkName,
		client.NetworkInspectOptions{},
	)

	if err == nil {
		// Verify that the existing network uses the
		// expected driver.
		if result.Network.Driver != "bridge" {
			return fmt.Errorf(
				"network %s must use the bridge driver",
				atlasNetworkName,
			)
		}

		return nil
	}

	// Only create the network if it does not exist.
	if !errdefs.IsNotFound(err) {
		return fmt.Errorf(
			"inspect Atlas network: %w",
			err,
		)
	}

	// Step 2: Create the missing network.
	_, err = m.client.NetworkCreate(
		ctx,
		atlasNetworkName,
		client.NetworkCreateOptions{
			Driver: "bridge",
			Labels: map[string]string{
				"atlas.managed": "true",
			},
		},
	)

	if err != nil {
		return fmt.Errorf(
			"create Atlas network: %w",
			err,
		)
	}

	return nil
}

// EnsureAtlasNetwork ensures that the shared Atlas bridge
// network exists without recreating a valid existing network.
func (m *Manager) EnsureAtlasNetwork(ctx context.Context) error {
	return m.ensureAtlasNetwork(ctx)
}

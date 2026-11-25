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
		return validateAtlasNetworkDriver(result.Network.Driver)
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
				labelManaged: "true",
			},
		},
	)

	if err == nil {
		return nil
	}

	if !errdefs.IsConflict(err) {
		return fmt.Errorf(
			"create Atlas network: %w",
			err,
		)
	}

	// A concurrent deploy (or atlas init) created the network between
	// our inspect and create. Re-inspect once and accept it only if it
	// passes the same validation as an existing network.
	result, err = m.client.NetworkInspect(
		ctx,
		atlasNetworkName,
		client.NetworkInspectOptions{},
	)
	if err != nil {
		return fmt.Errorf(
			"inspect Atlas network after create conflict: %w",
			err,
		)
	}

	return validateAtlasNetworkDriver(result.Network.Driver)
}

// validateAtlasNetworkDriver rejects an existing Atlas network that does
// not use the bridge driver.
func validateAtlasNetworkDriver(driver string) error {
	if driver != "bridge" {
		return fmt.Errorf(
			"network %s must use the bridge driver",
			atlasNetworkName,
		)
	}

	return nil
}

// EnsureAtlasNetwork ensures that the shared Atlas bridge
// network exists without recreating a valid existing network.
func (m *Manager) EnsureAtlasNetwork(ctx context.Context) error {
	return m.ensureAtlasNetwork(ctx)
}

package docker

import (
	"context"
	"fmt"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/volume"
	"github.com/moby/moby/client"
)

// atlasVolumeDriver is the only volume driver Atlas creates or reuses.
const atlasVolumeDriver = "local"

// volumeOwnerLabels returns the labels that mark a named volume as owned
// by an Atlas application.
func volumeOwnerLabels(appName string) map[string]string {
	return map[string]string{
		"atlas.managed": "true",
		"atlas.app":     appName,
	}
}

// volumeOwnedBy reports whether v is an Atlas-managed local volume that
// belongs to appName.
func volumeOwnedBy(v volume.Volume, appName string) bool {
	return v.Labels["atlas.managed"] == "true" &&
		v.Labels["atlas.app"] == appName &&
		v.Driver == atlasVolumeDriver
}

// ensureAppVolume makes sure the named volume exists and is owned by
// appName, creating it with owner labels when it is missing. It never
// relabels, updates, or removes an existing volume: a volume owned by
// anyone else is rejected with ErrVolumeNotOwned.
func (m *Manager) ensureAppVolume(
	ctx context.Context,
	appName string,
	volumeName string,
) error {
	inspected, err := m.client.VolumeInspect(
		ctx,
		volumeName,
		client.VolumeInspectOptions{},
	)
	if err == nil {
		return checkVolumeOwner(inspected.Volume, appName, volumeName)
	}

	if !errdefs.IsNotFound(err) {
		return fmt.Errorf("inspect volume %s: %w", volumeName, err)
	}

	created, err := m.client.VolumeCreate(
		ctx,
		client.VolumeCreateOptions{
			Name:   volumeName,
			Driver: atlasVolumeDriver,
			Labels: volumeOwnerLabels(appName),
		},
	)
	if err == nil {
		// Docker returns an existing volume of the same name without
		// applying the requested labels, so the result must be checked.
		return checkVolumeOwner(created.Volume, appName, volumeName)
	}

	if !errdefs.IsConflict(err) {
		return fmt.Errorf("create volume %s: %w", volumeName, err)
	}

	// Another creator won the race; check who owns the volume now.
	inspected, err = m.client.VolumeInspect(
		ctx,
		volumeName,
		client.VolumeInspectOptions{},
	)
	if err != nil {
		return fmt.Errorf("inspect volume %s: %w", volumeName, err)
	}

	return checkVolumeOwner(inspected.Volume, appName, volumeName)
}

// checkVolumeOwner returns ErrVolumeNotOwned unless v belongs to appName.
// The error never includes the volume's actual labels.
func checkVolumeOwner(v volume.Volume, appName, volumeName string) error {
	if !volumeOwnedBy(v, appName) {
		return fmt.Errorf("%w: volume %s", ErrVolumeNotOwned, volumeName)
	}

	return nil
}

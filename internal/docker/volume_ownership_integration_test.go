package docker

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

// TestVolumeOwnershipRejectedIntegration verifies that a deploy refuses
// a named volume it does not own, before any container is created, and
// never relabels the volume. Shared tier: deploys attach to
// atlas-network.
func TestVolumeOwnershipRejectedIntegration(t *testing.T) {
	requireSharedAtlasEnv(t)

	// Subtests have their own *testing.T, so resolve the manager here.
	manager := requireDocker(t)

	const imageName = "nginx:stable-alpine"
	requireCachedImage(t, manager, imageName)

	newSpec := func(t *testing.T, app, volumeName string) DeploySpec {
		return DeploySpec{
			Name:          app,
			Image:         imageName,
			HostPort:      freeHostPort(t),
			ContainerPort: 80,
			MemoryMB:      256,
			CPUs:          0.5,
			Volumes: []VolumeSpec{
				{Name: volumeName, ContainerPath: "/data"},
			},
		}
	}

	t.Run("foreign", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()

		volumeName := uniqueName(t, "atlas-own-foreign-vol")
		appA := uniqueName(t, "atlas-own-a")
		appB := uniqueName(t, "atlas-own-b")
		requireNamesUnused(ctx, t, manager, []string{appA, appB}, []string{volumeName})

		t.Cleanup(func() {
			cleanupTestResources(t, manager, []string{appA, appB}, []string{volumeName})
		})

		if _, err := manager.DeployFromSpec(ctx, newSpec(t, appA, volumeName)); err != nil {
			t.Fatalf("deploy %s: %v", appA, err)
		}
		requireVolumeOwnedBy(ctx, t, manager, volumeName, appA)

		_, err := manager.DeployFromSpec(ctx, newSpec(t, appB, volumeName))
		if !errors.Is(err, ErrVolumeNotOwned) {
			t.Fatalf("deploy %s with %s's volume: want ErrVolumeNotOwned, got %v", appB, appA, err)
		}

		requireContainerAbsent(ctx, t, manager, appB)
		// The owner's volume is untouched.
		requireVolumeOwnedBy(ctx, t, manager, volumeName, appA)
	})

	// Pre-existing volumes Atlas does not own: created directly through
	// the Docker API, as an operator or a pre-M2 Atlas would have.
	preexisting := []struct {
		name   string
		labels map[string]string
	}{
		{name: "unmanaged", labels: nil},
		{name: "managed-without-owner", labels: map[string]string{"atlas.managed": "true"}},
		{name: "owned-by-other-app", labels: map[string]string{"atlas.managed": "true", "atlas.app": "atlas-own-someone-else"}},
	}

	for _, tt := range preexisting {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()

			volumeName := uniqueName(t, "atlas-own-pre-vol")
			appC := uniqueName(t, "atlas-own-c")
			requireNamesUnused(ctx, t, manager, []string{appC}, []string{volumeName})

			t.Cleanup(func() {
				cleanupTestResources(t, manager, []string{appC}, []string{volumeName})
			})

			if _, err := manager.client.VolumeCreate(ctx, client.VolumeCreateOptions{
				Name:   volumeName,
				Driver: "local",
				Labels: tt.labels,
			}); err != nil {
				t.Fatalf("create test volume %s: %v", volumeName, err)
			}

			_, err := manager.DeployFromSpec(ctx, newSpec(t, appC, volumeName))
			if !errors.Is(err, ErrVolumeNotOwned) {
				t.Fatalf("deploy %s with %s volume: want ErrVolumeNotOwned, got %v", appC, tt.name, err)
			}

			requireContainerAbsent(ctx, t, manager, appC)

			// Atlas must not relabel volumes it rejected.
			result, err := manager.client.VolumeInspect(ctx, volumeName, client.VolumeInspectOptions{})
			if err != nil {
				t.Fatalf("inspect volume %s after rejected deploy: %v", volumeName, err)
			}
			if got := result.Volume.Labels; !maps.Equal(got, tt.labels) {
				t.Fatalf("volume %s labels changed: want %v, got %v", volumeName, tt.labels, got)
			}
		})
	}
}

// requireVolumeOwnedBy fails unless volumeName exists, uses the local
// driver, and carries Atlas ownership labels for app.
func requireVolumeOwnedBy(ctx context.Context, t *testing.T, manager *Manager, volumeName, app string) {
	t.Helper()

	result, err := manager.client.VolumeInspect(ctx, volumeName, client.VolumeInspectOptions{})
	if err != nil {
		t.Fatalf("inspect volume %s: %v", volumeName, err)
	}

	v := result.Volume
	if v.Driver != "local" {
		t.Errorf("volume %s driver = %q, want local", volumeName, v.Driver)
	}
	if got := v.Labels["atlas.managed"]; got != "true" {
		t.Errorf("volume %s label atlas.managed = %q, want true", volumeName, got)
	}
	if got := v.Labels["atlas.app"]; got != app {
		t.Errorf("volume %s label atlas.app = %q, want %q", volumeName, got, app)
	}
}

// requireContainerAbsent fails unless no container named name exists.
func requireContainerAbsent(ctx context.Context, t *testing.T, manager *Manager, name string) {
	t.Helper()

	_, err := manager.client.ContainerInspect(ctx, name, client.ContainerInspectOptions{})
	if err == nil {
		t.Fatalf("container %s exists; a rejected deploy must not create it", name)
	}
	if !errdefs.IsNotFound(err) {
		t.Fatalf("inspect container %s: %v", name, err)
	}
}

// requireNamesUnused refuses to run if any generated name already
// exists, so cleanup can never remove a resource the test did not
// create. VolumeCreate silently returns an existing volume, so this
// check matters for volumes in particular.
func requireNamesUnused(ctx context.Context, t *testing.T, manager *Manager, containers, volumes []string) {
	t.Helper()

	for _, name := range containers {
		_, err := manager.client.ContainerInspect(ctx, name, client.ContainerInspectOptions{})
		if err == nil {
			t.Fatalf("refusing to run: container %s already exists", name)
		}
		if !errdefs.IsNotFound(err) {
			t.Fatalf("inspect container %s: %v", name, err)
		}
	}
	for _, name := range volumes {
		_, err := manager.client.VolumeInspect(ctx, name, client.VolumeInspectOptions{})
		if err == nil {
			t.Fatalf("refusing to run: volume %s already exists", name)
		}
		if !errdefs.IsNotFound(err) {
			t.Fatalf("inspect volume %s: %v", name, err)
		}
	}
}

// cleanupTestResources force-removes the named containers, then the
// named volumes, using a fresh context. It is only ever called with
// names the test generated.
func cleanupTestResources(t *testing.T, manager *Manager, containers, volumes []string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	for _, name := range containers {
		_, err := manager.client.ContainerRemove(ctx, name, client.ContainerRemoveOptions{Force: true})
		if err != nil && !errdefs.IsNotFound(err) {
			t.Errorf("cleanup container %s: %v", name, err)
		}
	}
	// Volumes last: Docker refuses to remove a volume still in use.
	for _, name := range volumes {
		_, err := manager.client.VolumeRemove(ctx, name, client.VolumeRemoveOptions{})
		if err != nil && !errdefs.IsNotFound(err) {
			t.Errorf("cleanup volume %s: %v", name, err)
		}
	}
}

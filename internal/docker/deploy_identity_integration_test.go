package docker

import (
	"context"
	"testing"
	"time"

	"github.com/moby/moby/client"
)

// TestDeployIdentityLabelsIntegration deploys an app on the disposable
// daemon and asserts the schema v1 identity labels on the real container.
// Shared tier: the deploy attaches to atlas-network.
func TestDeployIdentityLabelsIntegration(t *testing.T) {
	requireSharedAtlasEnv(t)

	manager := requireDocker(t)

	const imageName = "nginx:stable-alpine"
	requireCachedImage(t, manager, imageName)

	name := uniqueName(t, "atlas-identity")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	spec := DeploySpec{
		Name:          name,
		Image:         imageName,
		HostPort:      freeHostPort(t),
		ContainerPort: 80,
		MemoryMB:      128,
		CPUs:          0.5,
	}

	id, err := manager.DeployFromSpec(ctx, spec)
	if id != "" {
		t.Cleanup(func() {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cleanupCancel()
			if _, err := manager.client.ContainerRemove(cleanupCtx, id, client.ContainerRemoveOptions{Force: true}); err != nil {
				t.Errorf("remove test container %s: %v", id, err)
			}
		})
	}
	if err != nil {
		t.Fatalf("deploy %s: %v", name, err)
	}

	result, err := manager.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatalf("inspect deployed container %s: %v", id, err)
	}
	if result.Container.Config == nil {
		t.Fatalf("container %s has no config", id)
	}
	labels := result.Container.Config.Labels

	for key, want := range map[string]string{
		"atlas.managed":        "true",
		"atlas.schema":         "1",
		"atlas.app":            name,
		"atlas.route.hostname": name + ".localhost",
		"atlas.route.port":     "80",
	} {
		if got := labels[key]; got != want {
			t.Errorf("label %s = %q, want %q", key, got, want)
		}
	}
	if got := labels["atlas.deploy.id"]; !deployIDPattern.MatchString(got) {
		t.Errorf("label atlas.deploy.id = %q, want 32 lowercase hex characters", got)
	}
}

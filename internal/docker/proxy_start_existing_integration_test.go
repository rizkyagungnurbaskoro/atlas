package docker

import (
	"context"
	"testing"
	"time"

	"github.com/moby/moby/client"
)

func TestStartAtlasProxyAlreadyRunningIntegration(t *testing.T) {
	requireSharedAtlasEnv(t)

	configPath := requireEnv(t, envProxyConfig)

	manager := requireDocker(t)

	ctx, cancel := context.WithTimeout(
		context.Background(),
		15*time.Second,
	)
	defer cancel()

	before, err := manager.client.ContainerInspect(
		ctx,
		atlasProxyContainer,
		client.ContainerInspectOptions{},
	)
	if err != nil {
		t.Fatalf("inspect proxy before startup (run: atlas init): %v", err)
	}

	if before.Container.State == nil ||
		!before.Container.State.Running {
		t.Fatal("atlas-proxy must be running (run: atlas init)")
	}

	originalID := before.Container.ID
	originalStartedAt := before.Container.State.StartedAt

	if err := manager.StartAtlasProxy(ctx, configPath); err != nil {
		t.Fatalf("StartAtlasProxy failed: %v", err)
	}

	after, err := manager.client.ContainerInspect(
		ctx,
		atlasProxyContainer,
		client.ContainerInspectOptions{},
	)
	if err != nil {
		t.Fatalf("inspect proxy after startup: %v", err)
	}

	if after.Container.State == nil ||
		!after.Container.State.Running {
		t.Fatal("proxy is no longer running")
	}

	if after.Container.ID != originalID {
		t.Fatalf(
			"proxy ID changed: before=%s after=%s",
			originalID,
			after.Container.ID,
		)
	}

	if after.Container.State.StartedAt != originalStartedAt {
		t.Fatalf(
			"proxy was restarted: before=%s after=%s",
			originalStartedAt,
			after.Container.State.StartedAt,
		)
	}

	t.Log("StartAtlasProxy preserved the existing running proxy")
}

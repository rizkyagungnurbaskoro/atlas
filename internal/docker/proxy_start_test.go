package docker

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/moby/moby/client"
)

func TestStartAtlasProxyAlreadyRunning(t *testing.T) {
	if os.Getenv("ATLAS_INTEGRATION_TEST") != "1" {
		t.Skip("set ATLAS_INTEGRATION_TEST=1 to enable")
	}

	configPath := os.Getenv("ATLAS_PROXY_CONFIG")
	if configPath == "" {
		t.Fatal("ATLAS_PROXY_CONFIG must be set")
	}

	manager, err := NewManager()
	if err != nil {
		t.Fatalf("create Docker manager: %v", err)
	}
	defer manager.Close()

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
		t.Fatalf("inspect proxy before startup: %v", err)
	}

	if before.Container.State == nil ||
		!before.Container.State.Running {
		t.Skip("requires an existing running atlas-proxy")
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

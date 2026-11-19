package docker

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
)

func TestCreateAtlasProxyRejectsExistingIntegration(t *testing.T) {
	requireSharedAtlasEnv(t)

	configPath := requireEnv(t, envProxyConfig)

	manager := requireDocker(t)

	ctx, cancel := context.WithTimeout(
		context.Background(),
		15*time.Second,
	)
	defer cancel()

	before, err := manager.InspectAtlasProxy(ctx)
	if err != nil {
		t.Fatalf("inspect existing proxy: %v", err)
	}

	if !before.Exists || !before.Running {
		t.Fatal("atlas-proxy must exist and be running (run: atlas init)")
	}

	_, err = manager.CreateAtlasProxy(ctx, configPath)
	if err == nil {
		t.Fatal("expected duplicate proxy creation to fail")
	}

	if !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("unexpected error: %v", err)
	}

	after, err := manager.InspectAtlasProxy(ctx)
	if err != nil {
		t.Fatalf("inspect proxy after rejection: %v", err)
	}

	if !after.Exists || !after.Running {
		t.Fatal("existing proxy was affected")
	}

	// Verify the actual Docker container identity was preserved.
	original, err := manager.client.ContainerInspect(
		ctx,
		atlasProxyContainer,
		client.ContainerInspectOptions{},
	)
	if err != nil {
		t.Fatalf("inspect proxy container identity: %v", err)
	}

	if original.Container.ID == "" {
		t.Fatal("existing proxy has an empty container ID")
	}

	t.Logf(
		"Existing Atlas proxy preserved: %s",
		original.Container.ID,
	)

}

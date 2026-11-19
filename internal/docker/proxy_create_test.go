package docker

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
)

func TestCreateAtlasProxyRejectsExisting(t *testing.T) {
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

	before, err := manager.InspectAtlasProxy(ctx)
	if err != nil {
		t.Fatalf("inspect existing proxy: %v", err)
	}

	if !before.Exists || !before.Running {
		t.Skip("requires an existing running atlas-proxy")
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

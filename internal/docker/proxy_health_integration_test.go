package docker

import (
	"context"
	"testing"
	"time"
)

func TestValidateRunningProxyIntegration(t *testing.T) {
	requireSharedAtlasEnv(t)

	manager := requireDocker(t)

	ctx, cancel := context.WithTimeout(
		context.Background(),
		15*time.Second,
	)
	defer cancel()

	status, err := manager.InspectAtlasProxy(ctx)
	if err != nil {
		t.Fatalf("inspect Atlas proxy: %v", err)
	}

	if !status.Exists || !status.Running {
		t.Fatal("atlas-proxy must exist and be running (run: atlas init)")
	}

	if err := manager.ValidateRunningProxy(ctx); err != nil {
		t.Fatalf("Nginx validation failed: %v", err)
	}

	t.Log("Active Atlas Nginx configuration is valid")
}

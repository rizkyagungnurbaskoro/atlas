package docker

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestValidateRunningProxyIntegration(t *testing.T) {
	if os.Getenv("ATLAS_INTEGRATION_TEST") != "1" {
		t.Skip("set ATLAS_INTEGRATION_TEST=1 to enable")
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

	status, err := manager.InspectAtlasProxy(ctx)
	if err != nil {
		t.Fatalf("inspect Atlas proxy: %v", err)
	}

	if !status.Exists || !status.Running {
		t.Skip("requires an existing running atlas-proxy")
	}

	if err := manager.ValidateRunningProxy(ctx); err != nil {
		t.Fatalf("Nginx validation failed: %v", err)
	}

	t.Log("Active Atlas Nginx configuration is valid")
}

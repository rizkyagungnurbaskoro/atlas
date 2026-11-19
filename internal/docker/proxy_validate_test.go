package docker

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestValidateAtlasProxyIntegration(t *testing.T) {
	if os.Getenv("ATLAS_INTEGRATION_TEST") != "1" {
		t.Skip("set ATLAS_INTEGRATION_TEST=1 to enable")
	}

	configPath := os.Getenv("ATLAS_PROXY_CONFIG")

	if configPath == "" {
		t.Fatal("ATLAS_PROXY_CONFIG must be set")
	}

	absolutePath, err := filepath.Abs(configPath)
	if err != nil {
		t.Fatalf("resolve config path: %v", err)
	}

	manager, err := NewManager()
	if err != nil {
		t.Fatalf("create Docker manager: %v", err)
	}
	defer manager.Close()

	ctx, cancel := context.WithTimeout(
		context.Background(),
		10*time.Second,
	)
	defer cancel()

	status, err := manager.InspectAtlasProxy(ctx)
	if err != nil {
		t.Fatalf("inspect proxy: %v", err)
	}

	if !status.Exists {
		t.Fatal("atlas-proxy does not exist")
	}

	if !status.Running {
		t.Fatal("atlas-proxy is not running")
	}

	if err := manager.ValidateAtlasProxy(ctx, absolutePath); err != nil {
		t.Fatalf("proxy configuration validation failed: %v", err)
	}

	t.Log("Atlas proxy configuration is valid")
}

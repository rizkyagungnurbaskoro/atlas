package docker

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestValidateAtlasProxyIntegration(t *testing.T) {
	requireSharedAtlasEnv(t)

	configPath := requireEnv(t, envProxyConfig)

	absolutePath, err := filepath.Abs(configPath)
	if err != nil {
		t.Fatalf("resolve config path: %v", err)
	}

	manager := requireDocker(t)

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
		t.Fatal("atlas-proxy does not exist (run: atlas init)")
	}

	if !status.Running {
		t.Fatal("atlas-proxy is not running")
	}

	if err := manager.ValidateAtlasProxy(ctx, absolutePath); err != nil {
		t.Fatalf("proxy configuration validation failed: %v", err)
	}

	t.Log("Atlas proxy configuration is valid")
}
